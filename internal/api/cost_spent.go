package api

import (
	"encoding/csv"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/recommender"
)

const (
	spentDays    = 7   // when not asked
	spentMaxDays = 366 // the history keeps a bit more
	spentMaxFind = 200 // characters
)

// SpentDay is what one day cost. Hours is how much of it was recorded: 0 for a
// day without any.
type SpentDay struct {
	Day   string  `json:"day"`
	Hours float64 `json:"hours"`
	Cost  float64 `json:"cost"`
	// Filled is true when it was worked out later from what Prometheus kept, at
	// the prices of the day this was installed.
	Filled bool `json:"filled,omitempty"`
}

// SpentRow is a workload, free room or unused volumes, and what it cost.
type SpentRow struct {
	Kind      string `json:"kind"` // workload, free, volumes, balancers, internet, unsplit
	Namespace string `json:"namespace,omitempty"`
	// Name of free room is its NodePool, or "group/" and the node group of the
	// provider; empty when the day did not say it.
	Name string  `json:"name,omitempty"`
	Cost float64 `json:"cost"`
	// Units is the average number of pods, nodes or volumes in the recorded hours;
	// 0 for the free room of one of several node groups, which is not recorded.
	Units float64 `json:"units"`
	// VolumesCost is the part of Cost, of a workload, for the volumes it mounts.
	VolumesCost float64 `json:"volumesCost,omitempty"`
	// FreeCost is the part of Cost, of a workload, that is its share of the free
	// room on nodes. Only when that was asked for.
	FreeCost float64 `json:"freeCost,omitempty"`
	// UsedCost is what a workload really used of MeasuredCost: what it held, free
	// room not included, on the days that say it (usedFrom) and where its use was
	// measured. Both are 0 when that is not known.
	UsedCost     float64 `json:"usedCost,omitempty"`
	MeasuredCost float64 `json:"measuredCost,omitempty"`
	// Before is what it cost in the period before, for as many hours; 0 when it
	// was not there. nil when that is not compared.
	Before *float64 `json:"before,omitempty"`
}

// CostSpent is what the recorded hours of the last days cost: money, not a rate
// per month, and nothing is added for hours that were not recorded.
type CostSpent struct {
	Currency string `json:"currency"`
	From     string `json:"from"` // UTC day
	To       string `json:"to"`   // included
	// Running is true when today is in it, which is not over.
	Running bool `json:"running"`
	// FirstDay is the oldest day of the history; empty when there is none.
	FirstDay string `json:"firstDay,omitempty"`
	// RecordedHours is how many of the Hours from From to To, or to now, are in it.
	RecordedHours float64 `json:"recordedHours"`
	Hours         float64 `json:"hours"`
	// Cost is of what was asked for, ClusterCost of everything.
	Cost        float64    `json:"cost"`
	ClusterCost float64    `json:"clusterCost"`
	Days        []SpentDay `json:"days"`
	Rows        []SpentRow `json:"rows"` // the most expensive first
	// Series is who made each of Days cost what it did, nil for a single day.
	Series *SpentSeries `json:"series,omitempty"`
	// daysText is Days and who made them in words, for spentText.
	daysText string
	// VolumesFrom is the first day that tells the volumes of workloads from their
	// nodes, empty when none does. Before it VolumesCost is not known.
	VolumesFrom string `json:"volumesFrom,omitempty"`
	// PoolsFrom is the first day that says on which NodePool or node group each
	// workload was, empty when none does. Free room is shared inside them from
	// then on, and over the whole cluster before.
	PoolsFrom string `json:"poolsFrom,omitempty"`
	// UsedFrom is the first day that says how much of what workloads held they
	// really used, empty when none does.
	UsedFrom string `json:"usedFrom,omitempty"`
	// LateFrom is the first day with a cost of load balancers (balancers) or
	// internet traffic (internet) in the cluster, when other costs are there
	// before it: those days have none, because it was not recorded or not there.
	LateFrom map[string]string `json:"lateFrom,omitempty"`
	// FreeShared is true when the free room is in the costs of the workloads.
	FreeShared bool `json:"freeShared,omitempty"`
	// PodOf is set when find was the name of a pod: the workload it is of, with
	// its namespace. The costs are those of all its pods.
	PodOf string `json:"podOf,omitempty"`
	// Before is the period before, nil when not enough of it was recorded.
	Before *SpentBefore `json:"before,omitempty"`
	// Namespaces is all that had a cost in those days, to choose from.
	Namespaces []string `json:"namespaces"`
	// Durable is false when a restart loses the history.
	Durable bool `json:"durable"`
	// RetentionDays is how many days are kept, fewer when they take more than
	// RetentionBytes (0 is no limit).
	RetentionDays  int   `json:"retentionDays"`
	RetentionBytes int64 `json:"retentionBytes,omitempty"`
}

// spentFilter says which costs are asked for; all when it is empty.
type spentFilter struct {
	namespace string
	find      *regexp.Regexp
}

// newSpentFilter reads find as a regular expression, upper and lower case
// alike. The error is for the person who wrote it.
func newSpentFilter(namespace, find string) (spentFilter, error) {
	f := spentFilter{namespace: strings.TrimSpace(namespace)}
	if find = strings.TrimSpace(find); find == "" {
		return f, nil
	}
	if len(find) > spentMaxFind {
		return f, fmt.Errorf("the regular expression is longer than %d characters", spentMaxFind)
	}
	re, err := regexp.Compile("(?i)" + find)
	if err != nil {
		return f, fmt.Errorf("%q is not a valid regular expression: %s", find, strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	f.find = re
	return f, nil
}

// has matches the name of the workload, load balancer or route, or "namespace/name".
// Free room and unused volumes have no name of their own, so a regular expression leaves them out.
func (f spentFilter) has(r costhistory.Row) bool {
	if f.namespace != "" && r.Namespace != f.namespace {
		return false
	}
	return f.find == nil || r.Kind != costhistory.Free && r.Kind != costhistory.Volumes && r.Kind != costhistory.Unsplit && (f.find.MatchString(r.Name) || f.find.MatchString(r.Namespace+"/"+r.Name))
}

func isCost(r costhistory.Row) bool {
	switch r.Kind {
	case sharedRoom, costhistory.Hours, costhistory.GPU, costhistory.Storage, costhistory.Price, costhistory.Priced, costhistory.Room, costhistory.Held, costhistory.Used, costhistory.Unmeasured, costhistory.Filled:
		return false
	}
	return true
}

// spentPeriod is the UTC days asked for, both included.
type spentPeriod struct{ from, to time.Time }

func lastDays(now time.Time, days int) spentPeriod {
	today := now.UTC().Truncate(24 * time.Hour)
	return spentPeriod{today.AddDate(0, 0, 1-days), today}
}

// newSpentPeriod reads what was asked for: a month (2006-01), a day
// (2006-01-02) or the last days, today included. The error is for the person
// who asked.
func newSpentPeriod(now time.Time, days int, month, day string) (spentPeriod, error) {
	today := now.UTC().Truncate(24 * time.Hour)
	month, day = strings.TrimSpace(month), strings.TrimSpace(day)
	var p spentPeriod
	switch {
	case month != "" && day != "":
		return p, errors.New("ask for a month or for a day, not for both")
	case month != "":
		from, err := time.Parse("2006-01", month)
		if err != nil {
			return p, fmt.Errorf("month has to be like 2006-01, not %q", month)
		}
		p = spentPeriod{from, from.AddDate(0, 1, -1)}
	case day != "":
		from, err := time.Parse(costhistory.DayLayout, day)
		if err != nil {
			return p, fmt.Errorf("day has to be like 2006-01-02, not %q", day)
		}
		p = spentPeriod{from, from}
	case days < 1 || days > spentMaxDays:
		return p, fmt.Errorf("days has to be a number from 1 to %d", spentMaxDays)
	default:
		return lastDays(now, days), nil
	}
	if p.from.After(today) {
		return p, fmt.Errorf("%s%s has not started yet (days are UTC)", month, day)
	}
	if p.to.After(today) {
		p.to = today
	}
	return p, nil
}

func buildSpent(rows []costhistory.Row, f spentFilter, now time.Time, p spentPeriod) *CostSpent {
	from, end := p.from, p.to.AddDate(0, 0, 1)
	s := &CostSpent{
		From: from.Format(costhistory.DayLayout), To: p.to.Format(costhistory.DayLayout), Running: now.Before(end),
		Days: make([]SpentDay, int(math.Round(end.Sub(from).Hours()/24))), Rows: []SpentRow{}, Namespaces: []string{},
	}
	if s.Running {
		end = now
	}
	s.Hours = end.Sub(from).Hours()
	at := map[string]*SpentDay{}
	for i := range s.Days {
		s.Days[i].Day = from.AddDate(0, 0, i).Format(costhistory.DayLayout)
		at[s.Days[i].Day] = &s.Days[i]
	}
	by := map[moveKey]*SpentRow{}
	use := useOf(rows)
	volumes, shared := map[moveKey]float64{}, map[moveKey]float64{}
	namespaces, late := map[string]bool{}, map[string]string{}
	for _, r := range rows {
		day := at[r.Day]
		if day == nil {
			continue
		}
		if r.Kind == costhistory.Hours {
			day.Hours += r.Units
			s.RecordedHours += r.Units
		}
		if r.Kind == costhistory.Filled {
			day.Filled = true
		}
		if r.Kind == costhistory.Storage {
			volumes[moveKey{costhistory.Workload, r.Namespace, r.Name}] += r.Units
			if s.VolumesFrom == "" || r.Day < s.VolumesFrom {
				s.VolumesFrom = r.Day
			}
		}
		if r.Kind == costhistory.Room && (s.PoolsFrom == "" || r.Day < s.PoolsFrom) {
			s.PoolsFrom = r.Day
		}
		if r.Kind == costhistory.Used && use.days[r.Day] && (s.UsedFrom == "" || r.Day < s.UsedFrom) {
			s.UsedFrom = r.Day
		}
		if r.Kind == sharedRoom {
			shared[moveKey{costhistory.Workload, r.Namespace, r.Name}] += r.Units
		}
		if !isCost(r) {
			continue
		}
		s.ClusterCost += r.Cost
		if slices.Contains(lateKinds, r.Kind) && (late[r.Kind] == "" || r.Day < late[r.Kind]) {
			late[r.Kind] = r.Day
		}
		if r.Namespace != "" {
			namespaces[r.Namespace] = true
		}
		if !f.has(r) {
			continue
		}
		day.Cost += r.Cost
		s.Cost += r.Cost
		k := moveKey{r.Kind, r.Namespace, r.Name}
		if by[k] == nil {
			by[k] = &SpentRow{Kind: r.Kind, Namespace: r.Namespace, Name: r.Name}
		}
		by[k].Cost += r.Cost
		if measured, used := use.of(r); measured > 0 {
			by[k].MeasuredCost += measured
			by[k].UsedCost += used
		}
		by[k].Units += r.Units
	}
	for _, d := range s.Days {
		if d.Hours > 0 {
			maps.DeleteFunc(late, func(_, day string) bool { return day <= d.Day })
			break
		}
	}
	s.LateFrom = late
	// Two samples can overlap by minutes.
	s.RecordedHours = min(s.RecordedHours, s.Hours)
	for k, r := range by {
		r.FreeCost = shared[k]
		r.VolumesCost = min(volumes[k], r.Cost-r.FreeCost)
		if s.RecordedHours > 0 {
			r.Units /= s.RecordedHours
		}
		s.Rows = append(s.Rows, *r)
	}
	sort.Slice(s.Rows, func(i, j int) bool {
		a, b := s.Rows[i], s.Rows[j]
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		return a.Kind+"/"+a.Namespace+"/"+a.Name < b.Kind+"/"+b.Namespace+"/"+b.Name
	})
	for ns := range namespaces {
		s.Namespaces = append(s.Namespaces, ns)
	}
	sort.Strings(s.Namespaces)
	return s
}

func (s *Server) spentRows(p spentPeriod) ([]costhistory.Row, error) {
	rows, err := s.costHistory.Rows(p.from.Format(costhistory.DayLayout), p.to.Format(costhistory.DayLayout))
	return joinMadeUp(splitFree(rows)), err
}

// getCostSpent godoc
// @Summary      What some days cost, by namespace and workload
// @Description  Money for the recorded hours of the last days, today included, or of a month or a day (UTC): not a rate per month, and hours that were not recorded are not in it. A day with filled was before this was installed, and worked out from Prometheus. Pods count under their workload. series has the free room and the five namespaces and workloads that cost the most, day by day, in the order of days; what is left of a day is everything else. before is the same of the period before, as long as this one, when enough of both was recorded. With format=csv there is one line per day and workload.
// @Tags         cluster
// @Produce      json
// @Produce      text/csv
// @Param        days       query     int     false  "How many days, today included (1 to 366)"  default(7)
// @Param        month      query     string  false  "A calendar month instead of the last days, such as 2026-01"
// @Param        day        query     string  false  "One day instead of the last days, such as 2026-01-31"
// @Param        namespace  query     string  false  "Only this namespace"
// @Param        find       query     string  false  "Regular expression (RE2) for the name of the workload, or namespace/name; upper and lower case alike. The name of a pod finds its workload"
// @Param        share      query     string  false  "free puts the free room on nodes into the costs of the workloads, in proportion to what each held that day on the same NodePool or node group"
// @Param        format     query     string  false  "csv for a file"
// @Success      200  {object}  CostSpent
// @Failure      400  {object}  map[string]interface{}  "the period or the regular expression is not valid"
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /costs/spent [get]
func (s *Server) getCostSpent(c *gin.Context) {
	if s.k8sClient == nil || s.costHistory == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	now := time.Now()
	days, _ := strconv.Atoi(c.DefaultQuery("days", strconv.Itoa(spentDays))) // 0 is refused
	period, err := newSpentPeriod(now, days, c.Query("month"), c.Query("day"))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	filter, err := newSpentFilter(c.Query("namespace"), c.Query("find"))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	rows, err := s.spentRows(period)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	filter, podOf := filter.forPod(rows, c.Query("find"))
	share := c.Query("share")
	if share != "" && share != "free" {
		c.JSON(400, gin.H{"error": fmt.Sprintf("share can only be free, not %q", share)})
		return
	}
	if share != "" {
		rows = shareFree(rows)
	}
	if c.Query("format") == "csv" {
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=costs-%s-%s.csv", period.from.Format(costhistory.DayLayout), period.to.Format(costhistory.DayLayout)))
		c.Header("Content-Type", "text/csv; charset=utf-8")
		if err := spentCSV(c.Writer, rows, filter, recommender.Currency(s.config)); err != nil {
			_ = c.Error(err)
		}
		return
	}
	spent := s.spent(rows, filter, now, period)
	spent.FreeShared, spent.PodOf = share != "", podOf
	spent.Series = spentSeries(rows, filter, spent.Days)
	s.addBefore(spent, rows, filter, now, period, c.Query("month") != "")
	c.JSON(200, spent)
}

func (s *Server) spent(rows []costhistory.Row, f spentFilter, now time.Time, p spentPeriod) *CostSpent {
	spent := buildSpent(rows, f, now, p)
	spent.Currency = recommender.Currency(s.config)
	spent.Durable = s.costHistoryDurable
	if first, err := s.costHistory.First(); err != nil {
		log.Printf("cost history: the first day could not be read: %v", err)
	} else {
		spent.FirstDay = first
	}
	spent.RetentionDays, spent.RetentionBytes = s.costRetention.Days(), s.costRetention.Bytes
	return spent
}

// spentCSV writes a line per day and workload, so a spreadsheet can add them up
// any way. recorded_hours is of the whole day. volumes_cost is the part of cost
// for the volumes that a workload mounts, empty when that was not recorded, and
// free_cost the part for free room, empty when that is not shared. source is
// prometheus for a day that was worked out later. used_cost is what a workload
// really used of measured_cost, both empty when that is not known.
func spentCSV(w interface{ Write([]byte) (int, error) }, rows []costhistory.Row, f spentFilter, currency string) error {
	filled := map[string]bool{}
	hours, volumes, shared := map[string]float64{}, map[costhistory.Row]float64{}, map[costhistory.Row]float64{}
	for _, r := range rows {
		switch r.Kind {
		case costhistory.Filled:
			filled[r.Day] = true
		case costhistory.Hours:
			hours[r.Day] += r.Units
		case costhistory.Storage:
			volumes[costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}] += r.Units
		case sharedRoom:
			shared[costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}] += r.Units
		}
	}
	use := useOf(rows)
	out := csv.NewWriter(w)
	_ = out.Write([]string{"day", "kind", "namespace", "name", "cost", "currency", "average_units", "recorded_hours", "volumes_cost", "free_cost", "source", "measured_cost", "used_cost"})
	number := func(v float64, digits int) string { return strconv.FormatFloat(v, 'f', digits, 64) }
	for _, r := range rows {
		if !isCost(r) || !f.has(r) {
			continue
		}
		units, mounted, room := "0.00", "", ""
		if part := shared[costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}]; part > 0 && r.Kind == costhistory.Workload {
			room = number(part, 6)
		}
		if _, known := volumes[costhistory.Row{Day: r.Day}]; known && r.Kind == costhistory.Workload {
			mounted = number(volumes[costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}], 6)
		}
		if h := hours[r.Day]; isGroupRoom(r.Kind, r.Name) && r.Units == 0 {
			units = "" // not recorded
		} else if h > 0 {
			units = number(r.Units/h, 2)
		}
		measured, used := "", ""
		if m, u := use.of(r); m > 0 {
			measured, used = number(m, 6), number(u, 6)
		}
		source := "recorded"
		if filled[r.Day] {
			source = "prometheus"
		}
		_ = out.Write([]string{r.Day, r.Kind, r.Namespace, r.Name, number(r.Cost, 6), currency, units, number(math.Min(hours[r.Day], 24), 1), mounted, room, source, measured, used})
	}
	out.Flush()
	return out.Error()
}

// spentName says what a row is.
func spentName(r SpentRow) string {
	switch r.Kind {
	case costhistory.Free:
		return "free room on nodes of " + poolName(r.Name, "no NodePool")
	case costhistory.Volumes:
		return r.Namespace + ": volumes no pod uses"
	case costhistory.Balancers:
		return r.Namespace + "/" + r.Name + ", load balancer"
	case costhistory.Internet:
		return r.Namespace + "/" + r.Name + ", internet traffic of the route"
	case costhistory.Unsplit:
		return "nodes of unknown size"
	}
	return r.Namespace + "/" + r.Name
}

// partsText says what the money went to, when that is more than one thing.
func partsText(s *CostSpent, money func(float64) string) string {
	var nodes, volumes, unused, balancers, internet, free, unsplit float64
	for _, r := range s.Rows {
		switch r.Kind {
		case costhistory.Workload:
			nodes += r.Cost - r.VolumesCost - r.FreeCost
			free += r.FreeCost
			volumes += r.VolumesCost
		case costhistory.Volumes:
			unused += r.Cost
		case costhistory.Balancers:
			balancers += r.Cost
		case costhistory.Internet:
			internet += r.Cost
		case costhistory.Free:
			free += r.Cost
		case costhistory.Unsplit:
			unsplit += r.Cost
		}
	}
	var parts []string
	for _, p := range []struct {
		name string
		cost float64
	}{
		{"room that workloads hold on nodes", nodes}, {"volumes in use", volumes}, {"volumes no pod uses", unused}, {"load balancers", balancers},
		{"internet traffic", internet}, {"free room on nodes", free}, {"nodes of unknown size", unsplit},
	} {
		if p.cost >= 0.005 {
			parts = append(parts, p.name+" "+money(p.cost))
		}
	}
	if len(parts) < 2 {
		return ""
	}
	text := "What it went to: " + strings.Join(parts, ", ") + "."
	if nodes > 0 && s.volumesLate() {
		text += " Volumes in use are counted with the nodes"
		if s.VolumesFrom != "" {
			text += " on the days before " + s.VolumesFrom
		}
		text += "."
	}
	for _, kind := range lateKinds {
		if from := s.LateFrom[kind]; from != "" && (kind == costhistory.Balancers && balancers > 0 || kind == costhistory.Internet && internet > 0) {
			text += fmt.Sprintf(" The first day with a cost of %s is %s: the days before have none of it.", map[string]string{costhistory.Balancers: "load balancers", costhistory.Internet: "internet traffic"}[kind], from)
		}
	}
	return text + "\n"
}

// sharedText says how the free room was shared.
func (s *CostSpent) sharedText() string {
	const inside = "shared inside each NodePool or node group by what each workload held there. DaemonSets take no part of it, and the room of a pool with nothing else is shared over the whole cluster."
	switch {
	case s.PoolsFrom == "":
		return "shared over the whole cluster by what each workload held on nodes."
	case s.late(s.PoolsFrom):
		return inside + " Before " + s.PoolsFrom + " all of it is, because the pools were not recorded."
	}
	return inside
}

// filledText says which days were not recorded but worked out; filledNote in the
// frontend's lib/spend.js.
func (s *CostSpent) filledText() string {
	n, last := 0, ""
	for _, d := range s.Days {
		if d.Filled {
			n, last = n+1, d.Day
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%s, the last one %s, were before this was installed: worked out from what Prometheus kept, at the prices of the day it was installed, with the volumes and load balancers that were still there and without internet traffic.\n", count(n, "day"), last)
}

// volumesLate is when some of the recorded days do not tell volumes from nodes.
func (s *CostSpent) volumesLate() bool { return s.late(s.VolumesFrom) }

// late is when a recorded day is before from, or from is empty.
func (s *CostSpent) late(from string) bool {
	for _, d := range s.Days {
		if d.Hours > 0 {
			return from == "" || d.Day < from
		}
	}
	return false
}

// spentText answers explain_costs for some days.
func spentText(s *CostSpent, asked, currency, path string) string {
	money := func(v float64) string { return moneyText(currency, v) }
	var b strings.Builder
	if s.RecordedHours <= 0 {
		return fmt.Sprintf("Nothing was recorded from %s to %s: costs are recorded every half hour from when this first ran, and days before that are only there when Prometheus had them.\n", s.From, s.To)
	}
	when, utc := fmt.Sprintf("From %s to %s", s.From, s.To), "UTC"
	if s.From == s.To {
		when = "On " + s.From
	}
	if s.Running {
		utc = "UTC, today so far included"
	}
	fmt.Fprintf(&b, "%s (%s) %s cost %s", when, utc, orText(asked, "the cluster"), money(s.Cost))
	if asked != "" {
		fmt.Fprintf(&b, ", %s of the %s of the whole cluster", sharePercent(s.Cost, s.ClusterCost), money(s.ClusterCost))
	}
	b.WriteString(". That is money for those days, not a rate per month.\n")
	if s.RecordedHours < s.Hours-1 {
		known := "were recorded"
		if s.filledText() != "" {
			known = "have a cost"
		}
		fmt.Fprintf(&b, "Only %.0f of the %.0f hours %s, and nothing is added for the others: the real cost is higher.\n", s.RecordedHours, s.Hours, known)
		if s.RetentionDays > 0 && len(s.Days) > s.RetentionDays {
			fmt.Fprintf(&b, "The history only keeps %s (COST_HISTORY_RETENTION).\n", count(s.RetentionDays, "day"))
		}
	}
	b.WriteString(s.beforeText(money))
	b.WriteString(s.filledText())
	if len(s.Rows) == 0 {
		b.WriteString("Nothing with a cost matches in those days.\n")
	}
	b.WriteString(partsText(s, money))
	if s.FreeShared {
		b.WriteString("The free room on nodes is in the amounts below, " + s.sharedText() + "\n")
	}
	b.WriteString(s.usedText(money))
	b.WriteString(s.daysText)
	byNamespace, usedIn := map[string]float64{}, map[string]*spentKnown{}
	var order []string
	for _, r := range s.Rows {
		if r.Namespace == "" {
			continue
		}
		if _, ok := byNamespace[r.Namespace]; !ok {
			order = append(order, r.Namespace)
			usedIn[r.Namespace] = &spentKnown{}
		}
		byNamespace[r.Namespace] += r.Cost
		usedIn[r.Namespace].add(r)
	}
	if len(order) > 1 {
		sort.SliceStable(order, func(i, j int) bool { return byNamespace[order[i]] > byNamespace[order[j]] })
		b.WriteString("By namespace:\n")
		for i, ns := range order {
			if i == mcpMaxLines {
				fmt.Fprintf(&b, "...and %s more\n", count(len(order)-i, "namespace"))
				break
			}
			fmt.Fprintf(&b, "- %s: %s%s\n", ns, money(byNamespace[ns]), usedIn[ns].part(money))
		}
	}
	if len(s.Rows) > 0 {
		b.WriteString("What cost the most:\n")
	}
	for i, r := range s.Rows {
		if i == mcpMaxLines {
			fmt.Fprintf(&b, "...and %d more\n", len(s.Rows)-i)
			break
		}
		var known spentKnown
		known.add(r)
		fmt.Fprintf(&b, "- %s: %s%s\n", spentName(r), money(r.Cost), known.part(money))
	}
	fmt.Fprintf(&b, "Estimated from list and Spot prices at the hours each one was there. It is not the bill: discounts, traffic between zones, snapshots and the control plane are not in it. See it: %s\n", path)
	return b.String()
}
