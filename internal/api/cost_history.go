package api

import (
	"context"
	"errors"
	"log"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	costSampleInterval = 30 * time.Minute
	// A sample counts for the time since the one before, so that a restart
	// loses nothing. After a longer gap nobody knows what was there.
	costSampleMax = time.Hour
	// costSampleSoon is how long after a start an overdue sample waits: what it
	// needs is still being read.
	costSampleSoon = 2 * time.Minute
	// A sample asks for the prices of volumes and the usage if nobody did
	// lately. Both can take minutes, so an incomplete one is tried again.
	costSampleTries = 6
	costSampleRetry = 2 * time.Minute
	costHistoryDays = 35 // of the chart
	costPeriodDays  = 7  // compared, at most
	costMovers      = 12
	// minDayHours is from when a day counts: less is not that day.
	minDayHours = 6.0
	// minRecordedHours is from when a day says what it cost. It is stricter:
	// nodes that only run at night or by day would weigh too much.
	minRecordedHours = 20.0
	// minMove is the change per month from which something is worth naming.
	minMove = 1.0
)

// CostDay is one day at its rate per month, so days that were not sampled in
// full can be compared.
type CostDay struct {
	Day          string  `json:"day"`
	Hours        float64 `json:"hours"` // sampled
	CostPerMonth float64 `json:"costPerMonth"`
}

// CostPeriod is several days in a row.
type CostPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
	Days int    `json:"days"` // with samples
	// Filled is how many of Days were before this was installed, and worked out
	// from what Prometheus kept.
	Filled       int     `json:"filled,omitempty"`
	CostPerMonth float64 `json:"costPerMonth"`
	// Holders is who held it, the most expensive first. Only in recorded of
	// /costs, when the cluster of now costs something else.
	Holders []CostHolder `json:"holders,omitempty"`
	// LeftOut is the kinds that no whole day has yet, and the day each is
	// recorded from: they are not in CostPerMonth.
	LeftOut map[string]string `json:"leftOut,omitempty"`
}

// CostHolder is a workload, free room or unused volumes, and what it cost over
// several days with the hours it was not there.
type CostHolder struct {
	Kind      string `json:"kind"` // workload, free, volumes, unsplit
	Namespace string `json:"namespace,omitempty"`
	// Name of free room is its NodePool, or "group/" and the node group of the
	// provider; empty when the days did not say it.
	Name         string  `json:"name,omitempty"`
	CostPerMonth float64 `json:"costPerMonth"`
	// UsedPerMonth is what a workload really used of MeasuredPerMonth, the part of
	// CostPerMonth with a known use. Both are 0 when that is not known.
	UsedPerMonth     float64 `json:"usedPerMonth,omitempty"`
	MeasuredPerMonth float64 `json:"measuredPerMonth,omitempty"`
}

// CostMove is a workload, free room or unused volumes whose cost changed.
type CostMove struct {
	Kind      string  `json:"kind"` // workload, free, volumes, unsplit
	Namespace string  `json:"namespace,omitempty"`
	Name      string  `json:"name,omitempty"`
	Before    float64 `json:"before"` // per month
	After     float64 `json:"after"`
	Change    float64 `json:"change"`
	// UnitsBefore and UnitsAfter are the average number of pods, nodes or
	// volumes.
	UnitsBefore float64 `json:"unitsBefore"`
	UnitsAfter  float64 `json:"unitsAfter"`
}

// CostHistory is the cost per day, and what changed between the last days and
// the ones before.
type CostHistory struct {
	Currency string    `json:"currency"`
	Days     []CostDay `json:"days"`
	// Before and After are nil until there are two whole days.
	Before *CostPeriod `json:"before,omitempty"`
	After  *CostPeriod `json:"after,omitempty"`
	Moves  []CostMove  `json:"moves"`
	// OtherChange is the sum of the changes not in Moves.
	OtherChange float64 `json:"otherChange"`
	// Prices is the prices that are not those of the days before: the part of the
	// change that is not the cluster's doing. It is in Moves already.
	Prices []PriceChange `json:"prices,omitempty"`
	// LeftOut is the kinds that the first days have none of, and the day each is
	// recorded from: they are in none of the amounts here.
	LeftOut map[string]string `json:"leftOut,omitempty"`
	// Durable is false when a restart loses the history.
	Durable bool `json:"durable"`
}

func newCostHistory(cfg *config.Config) (store costhistory.Store, retention costhistory.Retention, durable bool) {
	retention, err := costhistory.ParseRetention(cfg.CostHistoryRetention, cfg.CostHistoryRetentionSize)
	if err != nil {
		log.Printf("cost history: COST_HISTORY_RETENTION or COST_HISTORY_RETENTION_SIZE: %v; keeping %s", err, retention)
	}
	if dsn := cfg.CostHistoryDSN; dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ps, err := costhistory.NewPostgres(ctx, dsn, retention)
		if err == nil {
			return ps, retention, true
		}
		log.Printf("cost history: Postgres unavailable, keeping it in memory: %v", err)
	}
	return costhistory.NewMemStore(retention), retention, false
}

// startCostSampler records what everything costs every half hour until ctx
// ends. Each sample stands for the time since the one before, also when another
// process took that one.
func (s *Server) startCostSampler(ctx context.Context) {
	if s.k8sClient == nil || s.costHistory == nil {
		return
	}
	go func() {
		started := time.Now()
		wait := s.firstCostSample(started)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if err := retry(ctx, costSampleTries, costSampleRetry, func() error { return s.sampleCosts(ctx, started) }); err != nil && ctx.Err() == nil {
				log.Printf("cost history: this half hour is not recorded yet: %v", err)
			}
			s.attentionReport(ctx) // so that the Overview has one to open with
			wait = costSampleInterval
		}
	}()
}

// firstCostSample is how long to wait after a start: until half an hour after
// the last sample.
func (s *Server) firstCostSample(now time.Time) time.Duration {
	last, err := s.costHistory.Last()
	if err != nil || last.IsZero() {
		return costSampleInterval
	}
	return min(max(last.Add(costSampleInterval).Sub(now), costSampleSoon), costSampleInterval)
}

// uncounted is the time before now that no sample stands for yet: since the
// last one, or since started when there is none, up to costSampleMax.
func uncounted(last, started, now time.Time) time.Duration {
	if last.IsZero() {
		last = started
	}
	return min(max(now.Sub(last), 0), costSampleMax)
}

// retry calls do until it works, at most tries times, and returns its last
// error.
func retry(ctx context.Context, tries int, wait time.Duration, do func() error) error {
	for {
		err := do()
		tries--
		if err == nil || tries <= 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// sampleCosts records one sample, or says why it cannot. An incomplete report
// would look like a change of the cost later. started is when this process did.
func (s *Server) sampleCosts(ctx context.Context, started time.Time) error {
	report, err := s.costReport(ctx)
	if err != nil {
		return err
	}
	if !report.complete {
		return errors.New(strings.Join(append([]string{"prices, volumes or load balancers are missing."}, report.Notes...), " "))
	}
	if report.UsageSource == "" && s.config.PrometheusURL != "" {
		return errors.New(noUsageNote(s.config))
	}
	last, err := s.costHistory.Last()
	if err != nil {
		return err
	}
	now := time.Now()
	d := uncounted(last, started, now)
	if d < time.Minute { // another replica was just here
		return nil
	}
	return s.costHistory.Add(now, splitCostRows(report, now, d))
}

// splitCostRows is costRows for the d before now, each day with its part.
func splitCostRows(r *CostReport, now time.Time, d time.Duration) []costhistory.Row {
	midnight := now.UTC().Truncate(24 * time.Hour)
	today := now.Sub(midnight)
	if today >= d {
		return costRows(r, now, d)
	}
	rows := costRows(r, midnight.Add(-time.Second), d-today)
	if today > 0 {
		rows = append(rows, costRows(r, now, today)...)
	}
	return rows
}

// costRows is what a report costs over d, on the day of now.
func costRows(r *CostReport, now time.Time, d time.Duration) []costhistory.Row {
	day := now.UTC().Format(costhistory.DayLayout)
	hours := d.Hours()
	rows := []costhistory.Row{{Day: day, Kind: costhistory.Hours, Units: hours}, {Day: day, Kind: costhistory.Storage}, {Day: day, Kind: costhistory.Used, Units: hours}}
	add := func(kind, namespace, name string, perMonth, units float64) {
		if perMonth > 0 {
			rows = append(rows, costhistory.Row{Day: day, Kind: kind, Namespace: namespace, Name: name, Cost: perMonth / hoursPerMonth * hours, Units: units * hours})
		}
	}
	for _, ns := range r.Namespaces {
		for _, w := range ns.Workloads {
			add(costhistory.Workload, ns.Name, w.Name, w.CostPerMonth, float64(w.Pods))
			if w.StoragePerMonth > 0 {
				rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Storage, Namespace: ns.Name, Name: w.Name, Units: w.StoragePerMonth / hoursPerMonth * hours})
			}
		}
		rows = append(rows, usedRows(ns, day, hours)...)
		add(costhistory.Volumes, ns.Name, "", ns.UnusedVolumesPerMonth, float64(ns.UnusedVolumes))
	}
	for _, b := range r.LoadBalancers {
		if b.CostPerMonth != nil {
			add(costhistory.Balancers, b.Namespace, b.Name, *b.CostPerMonth, 1/float64(b.SharedBy))
		}
	}
	if r.Network != nil {
		for _, route := range r.Network.Routes {
			add(costhistory.Internet, route.Namespace, route.Name, route.CostPerMonth, route.GBPerDay)
		}
	}
	// One row for all nodes without a NodePool, as the days before node groups
	// had a name have it: a new name would show as new cost.
	var other FreeRoom
	for _, p := range r.FreeRoom {
		if p.NodePool == "" {
			other.CostPerMonth += p.CostPerMonth
			other.Nodes += p.Nodes
			continue
		}
		add(costhistory.Free, "", p.NodePool, p.CostPerMonth, float64(p.Nodes))
	}
	add(costhistory.Free, "", "", other.CostPerMonth, float64(other.Nodes))
	add(costhistory.Unsplit, "", "", r.UnsplitPerMonth, 0)
	rows = append(rows, priceRows(r, day, hours)...)
	rows = append(rows, poolRows(r, day, hours)...)
	if g := r.GPU; g != nil && g.GPUs > 0 && g.CostPerMonth > 0 {
		rows = append(rows,
			costhistory.Row{Day: day, Kind: costhistory.GPU, Name: costhistory.GPUMoney, Units: g.CostPerMonth / hoursPerMonth * hours},
			costhistory.Row{Day: day, Kind: costhistory.GPU, Name: costhistory.GPUHours, Units: g.GPUs * hours})
	}
	return rows
}

// recordedGPUPrice is what a GPU cost an hour in the last days, 0 when none
// was recorded. After a restart at night there is no GPU node to price.
func (s *Server) recordedGPUPrice() float64 {
	if s.costHistory == nil {
		return 0
	}
	now := time.Now().UTC()
	rows, err := s.costHistory.Rows(now.AddDate(0, 0, -usage.GPUHourDays).Format(costhistory.DayLayout), now.Format(costhistory.DayLayout))
	if err != nil {
		log.Printf("cost history: the price of the GPUs could not be read: %v", err)
		return 0
	}
	sum := map[string]float64{}
	for _, r := range rows {
		if r.Kind == costhistory.GPU {
			sum[r.Name] += r.Units
		}
	}
	if sum[costhistory.GPUHours] <= 0 {
		return 0
	}
	return sum[costhistory.GPUMoney] / sum[costhistory.GPUHours]
}

// getCostHistory godoc
// @Summary      Cost per day, and what changed
// @Description  The estimated cost of each day, sampled every half hour, and the workloads, free room and unused volumes whose cost changed most between the last days (up to 7) and the ones before. A new history is filled with the days before it that Prometheus still has.
// @Tags         cluster
// @Produce      json
// @Success      200  {object}  CostHistory
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /costs/history [get]
func (s *Server) getCostHistory(c *gin.Context) {
	if s.k8sClient == nil || s.costHistory == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	h, err := s.costHistoryReport(time.Now().UTC())
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, h)
}

func (s *Server) costHistoryReport(now time.Time) (*CostHistory, error) {
	rows, err := s.costHistory.Rows(now.AddDate(0, 0, -costHistoryDays).Format(costhistory.DayLayout), now.Format(costhistory.DayLayout))
	if err != nil {
		return nil, err
	}
	h := buildCostHistory(rows, now)
	h.Currency = recommender.Currency(s.config)
	h.Durable = s.costHistoryDurable
	return h, nil
}

// recordedCosts is what the whole days of the last week cost, as a rate per
// month, or nil when none was recorded.
func (s *Server) recordedCosts(now time.Time) *CostPeriod {
	if s.costHistory == nil {
		return nil
	}
	now = now.UTC()
	rows, err := s.costHistory.Rows(now.AddDate(0, 0, -costPeriodDays).Format(costhistory.DayLayout), now.AddDate(0, 0, -1).Format(costhistory.DayLayout))
	if err != nil {
		log.Printf("cost history: the last days could not be read: %v", err)
		return nil
	}
	return recordedPeriod(rows)
}

// recordedDays is how many hours were recorded of each day, and the days, in
// order, of which enough were.
func recordedDays(rows []costhistory.Row) (hours map[string]float64, days []string) {
	hours = map[string]float64{}
	for _, r := range rows {
		if r.Kind == costhistory.Hours {
			hours[r.Day] += r.Units
		}
	}
	for day, h := range hours {
		if h >= minRecordedHours {
			days = append(days, day)
		}
	}
	sort.Strings(days)
	return hours, days
}

func recordedPeriod(rows []costhistory.Row) *CostPeriod {
	hours, days := recordedDays(rows)
	if len(days) == 0 {
		return nil
	}
	rows = splitFree(rows)
	rows, left := lateRates(rows, hours, days)
	p, by := costPeriod(rows, hours, days)
	p.LeftOut = left
	measured, used := usedIn(rows, hours, days)
	for k, v := range by {
		if v[0] >= 0.01 {
			p.Holders = append(p.Holders, CostHolder{Kind: k.kind, Namespace: k.namespace, Name: k.name, CostPerMonth: v[0], UsedPerMonth: used[k], MeasuredPerMonth: measured[k]})
		}
	}
	sort.Slice(p.Holders, func(i, j int) bool {
		a, b := p.Holders[i], p.Holders[j]
		if a.CostPerMonth != b.CostPerMonth {
			return a.CostPerMonth > b.CostPerMonth
		}
		return a.Kind+"/"+a.Namespace+"/"+a.Name < b.Kind+"/"+b.Namespace+"/"+b.Name
	})
	return p
}

// lateRates makes the kinds that are recorded for fewer of the days count at
// the rate of the days that have them whole: as if free on the others, the
// month would be too cheap. The day one starts on has only a part of it. A
// kind without a whole day yet is left out, with the day it starts on.
func lateRates(rows []costhistory.Row, hours map[string]float64, days []string) (out []costhistory.Row, left map[string]string) {
	from := map[string]string{}
	for _, r := range rows {
		if slices.Contains(lateKinds, r.Kind) && (from[r.Kind] == "" || r.Day < from[r.Kind]) {
			from[r.Kind] = r.Day
		}
	}
	scale := map[string]float64{}
	for kind, first := range from {
		if first <= days[0] {
			continue // there from the start
		}
		all, whole := 0.0, 0.0
		for _, d := range days {
			all += hours[d]
			if d > first {
				whole += hours[d]
			}
		}
		if whole > 0 {
			scale[kind] = all / whole
			continue
		}
		scale[kind] = 0
		if left == nil {
			left = map[string]string{}
		}
		left[kind] = first
	}
	if len(scale) == 0 {
		return rows, nil
	}
	for _, r := range rows {
		if by, late := scale[r.Kind]; late {
			if by == 0 || r.Day <= from[r.Kind] {
				continue
			}
			r.Cost *= by
			r.Units *= by
		}
		out = append(out, r)
	}
	return out, left
}

type moveKey struct{ kind, namespace, name string }

// lateKinds were not recorded from the start of the history.
var lateKinds = []string{costhistory.Balancers, costhistory.Internet}

// sameKinds leaves out the late kinds that the first day has none of and a
// later one does, and says from when they are there: they would look like a
// cost that went up.
func sameKinds(rows []costhistory.Row) (same []costhistory.Row, left map[string]string) {
	first := ""
	from := map[string]string{}
	for _, r := range rows {
		if first == "" || r.Day < first {
			first = r.Day
		}
		if slices.Contains(lateKinds, r.Kind) && (from[r.Kind] == "" || r.Day < from[r.Kind]) {
			from[r.Kind] = r.Day
		}
	}
	maps.DeleteFunc(from, func(_, day string) bool { return day == first })
	if len(from) == 0 {
		return rows, nil
	}
	return slices.DeleteFunc(slices.Clone(rows), func(r costhistory.Row) bool { return from[r.Kind] != "" }), from
}

func buildCostHistory(rows []costhistory.Row, now time.Time) *CostHistory {
	h := &CostHistory{Days: []CostDay{}, Moves: []CostMove{}}
	rows, h.LeftOut = sameKinds(rows)
	hours := map[string]float64{}
	cost := map[string]float64{}
	var order []string // rows come by day
	for _, r := range rows {
		if r.Kind == costhistory.Hours {
			hours[r.Day] += r.Units
			order = append(order, r.Day)
			continue
		}
		cost[r.Day] += r.Cost
	}
	sort.Strings(order)
	today := now.UTC().Format(costhistory.DayLayout)
	var whole []string
	for _, day := range order {
		if hours[day] <= 0 {
			continue
		}
		h.Days = append(h.Days, CostDay{Day: day, Hours: hours[day], CostPerMonth: cost[day] / hours[day] * hoursPerMonth})
		// Today is not over: its quiet hours may still come.
		if day != today && hours[day] >= minDayHours {
			whole = append(whole, day)
		}
	}
	n := min(len(whole)/2, costPeriodDays)
	if n == 0 {
		return h
	}
	beforeDays, afterDays := whole[len(whole)-2*n:len(whole)-n], whole[len(whole)-n:]
	before, movesBefore := costPeriod(rows, hours, beforeDays)
	after, movesAfter := costPeriod(rows, hours, afterDays)
	h.Before, h.After = before, after
	sampled := 0.0
	for _, d := range afterDays {
		sampled += hours[d]
	}
	h.Prices = priceChanges(rows, beforeDays, afterDays, sampled)
	if h.LeftOut[costhistory.Balancers] != "" {
		h.Prices = slices.DeleteFunc(h.Prices, func(p PriceChange) bool { return p.What == priceBalancer })
	}

	all := map[moveKey]*CostMove{}
	at := func(k moveKey) *CostMove {
		if all[k] == nil {
			all[k] = &CostMove{Kind: k.kind, Namespace: k.namespace, Name: k.name}
		}
		return all[k]
	}
	for k, v := range movesBefore {
		m := at(k)
		m.Before, m.UnitsBefore = v[0], v[1]
	}
	for k, v := range movesAfter {
		m := at(k)
		m.After, m.UnitsAfter = v[0], v[1]
	}
	moves := make([]CostMove, 0, len(all))
	for _, m := range all {
		m.Change = m.After - m.Before
		moves = append(moves, *m)
	}
	sort.Slice(moves, func(i, j int) bool {
		a, b := moves[i], moves[j]
		if x, y := math.Abs(a.Change), math.Abs(b.Change); x != y {
			return x > y
		}
		return a.Kind+"/"+a.Namespace+"/"+a.Name < b.Kind+"/"+b.Namespace+"/"+b.Name
	})
	for _, m := range moves {
		if len(h.Moves) < costMovers && math.Abs(m.Change) >= minMove {
			h.Moves = append(h.Moves, m)
		} else {
			h.OtherChange += m.Change
		}
	}
	return h
}

// costPeriod adds up some days as a rate per month, in all and by who: cost
// and average units.
func costPeriod(rows []costhistory.Row, hours map[string]float64, days []string) (*CostPeriod, map[moveKey][2]float64) {
	p := &CostPeriod{From: days[0], To: days[len(days)-1], Days: len(days)}
	in := map[string]bool{}
	sampled := 0.0
	for _, d := range days {
		in[d] = true
		sampled += hours[d]
	}
	by := map[moveKey][2]float64{}
	for _, r := range rows {
		if in[r.Day] && r.Kind == costhistory.Filled {
			p.Filled++
		}
		if !in[r.Day] || !isCost(r) {
			continue
		}
		perMonth := r.Cost / sampled * hoursPerMonth
		p.CostPerMonth += perMonth
		k := moveKey{r.Kind, r.Namespace, r.Name}
		v := by[k]
		by[k] = [2]float64{v[0] + perMonth, v[1] + r.Units/sampled}
	}
	return p, by
}
