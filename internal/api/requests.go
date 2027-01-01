package api

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"math"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	requestsCacheTTL = time.Minute
	// Today is read again after this: it changes little, and reading it is work
	// for Prometheus.
	usageDaysTTL     = 6 * time.Hour
	usageDaysRetry   = 10 * time.Minute
	usageDays        = 14 // that are over, and today
	usageDaysFirst   = 7  // what is waited for; the week before follows
	usageDaysEvery   = time.Hour
	usageDaysTimeout = 20 * time.Minute

	requestMargin    = 1.2 // on top of what was used
	minCPURequest    = 0.025
	minMemoryRequest = 32.0 / 1024
	// Smaller changes are not worth the restart.
	minCPUChange    = 0.05
	minMemoryChange = 64.0 / 1024
	minChangeShare  = 0.2
	minHistory      = 24 * time.Hour
	// The parts of days add up, and the last one counts as whole from here. All
	// readings are used in any case: a peak is a peak.
	wholeDay = 0.9
)

// ResourceFit is what a container requests of one resource, in cores or GiB,
// next to what it used.
type ResourceFit struct {
	Request float64 `json:"request"` // 0 when it requests nothing
	Limit   float64 `json:"limit,omitempty"`
	// Used is measured: the p95 of the busiest day for CPU, the highest
	// reading for memory.
	Used float64 `json:"used"`
	// Suggested is Used plus a margin; the same as Request when that is close
	// enough.
	Suggested float64 `json:"suggested"`
}

// nearLimitShare is from which part of its limit memory is near it.
const nearLimitShare = 0.95

// ContainerFit is a container of a workload. The figures are those of its pod
// that uses the most.
type ContainerFit struct {
	Name      string      `json:"name"`
	CPU       ResourceFit `json:"cpu"`
	Memory    ResourceFit `json:"memory"`
	OOMKilled bool        `json:"oomKilled,omitempty"`
	// NearLimit is true when its memory came within 5% of the limit. Use cannot
	// go above it, so what it needs can be more than was measured.
	NearLimit bool `json:"nearLimit,omitempty"`
}

// WorkloadFit is a workload whose requests do not fit what it uses.
type WorkloadFit struct {
	Namespace  string         `json:"namespace"`
	Name       string         `json:"name"`
	Type       string         `json:"type,omitempty"`
	Pods       int            `json:"pods"`
	Days       int            `json:"days"` // with a reading
	Containers []ContainerFit `json:"containers"`
	Lower      bool           `json:"lower"` // some request can go down
	Raise      bool           `json:"raise"` // some request is below the use, or a memory limit was too low
	// The change of all its pods together; negative is less.
	CPUChange    float64 `json:"cpuChange"`
	MemoryChange float64 `json:"memoryChange"`
	// RoomPerMonth is what the room it gives back costs now. It is only saved
	// when a node goes.
	RoomPerMonth float64 `json:"roomPerMonth"`
}

// NodesToSpare is nodes whose pods fit on the others.
type NodesToSpare struct {
	Nodes        int     `json:"nodes"`
	CostPerMonth float64 `json:"costPerMonth"`
	// Names are the nodes that were emptied to count them. Often another one of
	// the pool could go in its place.
	Names []string `json:"names,omitempty"`
	// Groups is the part of the above in node groups that Karpenter does not
	// manage: somebody, or their autoscaler, has to make those smaller.
	Groups []GroupToSpare `json:"groups,omitempty"`
	// Tight is the ones among Names whose pods only just fit. Karpenter often
	// finds no room for them. Only in spareNow of /requests.
	Tight []TightFit `json:"tight,omitempty"`
}

// GroupToSpare is the nodes that could go from one node group.
type GroupToSpare struct {
	Name         string   `json:"name"`
	Nodes        int      `json:"nodes"`
	CostPerMonth float64  `json:"costPerMonth"`
	Names        []string `json:"names"`
}

// RequestSum is cores and GiB, never negative.
type RequestSum struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
}

// RequestReport compares what the workloads request with what they use.
type RequestReport struct {
	Workloads []WorkloadFit `json:"workloads"`
	Fitting   int           `json:"fitting"` // workloads whose requests are fine
	TooNew    int           `json:"tooNew"`  // under a day of readings
	// The sum of the changes, up and down.
	CPUChange    float64 `json:"cpuChange"`
	MemoryChange float64 `json:"memoryChange"`
	// Less and More are its two sides: what some containers would give back is
	// taken again by those that request too little.
	Less RequestSum `json:"less"`
	More RequestSum `json:"more"`
	// What could go from the NodePools and node groups with the requests of today, and
	// with the suggested ones.
	SpareNow   NodesToSpare `json:"spareNow"`
	SpareAfter NodesToSpare `json:"spareAfter"`
	// Pools is the NodePools that other nodes could hold for less once the
	// requests fit, the largest saving first.
	Pools []FittedPool `json:"pools"`
	// PoolsPending is true while that is not worked out: no pools says nothing then.
	PoolsPending bool `json:"poolsPending,omitempty"`
	Nodes        int  `json:"nodes"` // the nodes that were looked at
	// NewNodes is the nodes left out because they started in the last day.
	NewNodes int    `json:"newNodes,omitempty"`
	Currency string `json:"currency"`
	Days     int    `json:"days"` // whole days read so far
	// Since is the oldest reading; empty when it is not known.
	Since string `json:"since,omitempty"`
	// Loading is true until every day has been read once; the suggestions can
	// still change a lot.
	Loading bool     `json:"loading"`
	Notes   []string `json:"notes"`

	onNode map[string]nodeChange // by node, what the suggestions change
}

type containerDayReader interface {
	ContainerDay(ctx context.Context, end time.Time, part time.Duration) (*usage.ContainerDay, error)
}

// usageDayStore keeps the days that are over (usage.PostgresDays).
type usageDayStore interface {
	Load(ctx context.Context, from string) (map[string]*usage.ContainerDay, error)
	Save(ctx context.Context, date string, day *usage.ContainerDay, keepFrom string) error
	Close()
}

// usageHistory reads what containers used today and on the days before, in the
// background. A day that is over does not change, so it is read once.
type usageHistory struct {
	reader containerDayReader
	store  usageDayStore // nil without a database

	mu      sync.Mutex
	over    map[string]*usage.ContainerDay // by date, only days that are over
	today   *usage.ContainerDay            // so far, when it was read
	readFor string                         // the date of today
	loaded  bool                           // from the store
	readAt  time.Time
	running bool
	err     error
}

func dayStart(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour) }

func dateBefore(now time.Time, days int) string {
	return dayStart(now).AddDate(0, 0, -days).Format(usage.DayLayout)
}

// get returns the days known now, today first, and starts reading when they are
// old. An empty day is not known. loading is true until those of the last week
// have been looked for once: a quiet day alone would suggest too little for a
// workload that is busy on others.
func (h *usageHistory) get(now time.Time) (days []*usage.ContainerDay, loading bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ttl := usageDaysTTL
	if h.err != nil {
		ttl = usageDaysRetry
	}
	if !h.running && (h.readAt.IsZero() || now.Sub(h.readAt) > ttl || (h.err == nil && h.readFor != dateBefore(now, 0))) {
		h.running = true
		go h.read(now)
	}
	missing := false
	for ago := 0; ago <= usageDays; ago++ {
		day := h.over[dateBefore(now, ago)]
		if h.readFor == dateBefore(now, ago) && day == nil {
			day = h.today // after midnight what was read of it still counts
		}
		if day == nil {
			missing = missing || (ago > 0 && ago <= usageDaysFirst)
			day = &usage.ContainerDay{}
		}
		days = append(days, day)
	}
	// Today alone can only add to what a whole week says.
	return days, h.readAt.IsZero() && missing, h.err
}

func (h *usageHistory) read(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), usageDaysTimeout)
	defer cancel()
	started := time.Now()
	err := h.readDays(ctx, now)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.err, h.readAt, h.running = err, now.Add(time.Since(started)), false
}

func (h *usageHistory) readDays(ctx context.Context, now time.Time) error {
	oldest := dateBefore(now, usageDays)
	if h.store != nil && !h.loaded {
		// Without them Prometheus is asked again, so it is no reason to stop.
		if kept, err := h.store.Load(ctx, oldest); err != nil {
			log.Printf("days of use: the kept ones could not be read: %v", err)
		} else {
			h.mu.Lock()
			h.over, h.loaded = kept, true
			h.mu.Unlock()
		}
	}
	part := now.Sub(dayStart(now))
	today, err := h.reader.ContainerDay(ctx, now, part)
	if err != nil {
		return err
	}
	if today.Coverage == 0 { // Prometheus cannot say
		today.Coverage = part.Hours() / 24
	}
	h.mu.Lock()
	h.today, h.readFor = today, dateBefore(now, 0)
	if h.over == nil {
		h.over = map[string]*usage.ContainerDay{}
	}
	for date := range h.over {
		if date < oldest {
			delete(h.over, date)
		}
	}
	h.mu.Unlock()
	for ago := 1; ago <= usageDays; ago++ {
		date := dateBefore(now, ago)
		h.mu.Lock()
		known := h.over[date] != nil
		h.mu.Unlock()
		if known {
			continue
		}
		day, err := h.reader.ContainerDay(ctx, dayStart(now).AddDate(0, 0, 1-ago), 24*time.Hour)
		if err != nil {
			return err
		}
		if len(day.Containers) == 0 {
			break // before Prometheus's oldest
		}
		h.mu.Lock()
		h.over[date] = day
		h.mu.Unlock()
		if h.store != nil {
			if err := h.store.Save(ctx, date, day, oldest); err != nil {
				log.Printf("days of use: %s is not kept: %v", date, err)
			}
		}
	}
	return nil
}

// newUsageDayStore is nil without a database. It shares the one of the costs.
func newUsageDayStore(cfg *config.Config) usageDayStore {
	if cfg.CostHistoryDSN == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	store, err := usage.NewPostgresDays(ctx, cfg.CostHistoryDSN)
	if err != nil {
		log.Printf("days of use: Postgres unavailable, keeping them in memory: %v", err)
		return nil
	}
	return store
}

// startUsageDays reads each day before Prometheus drops it, also when nobody
// opens the page. Without a store it waits until somebody asks.
func (s *Server) startUsageDays(ctx context.Context) {
	h := s.usageHistory
	if h == nil || h.store == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(usageDaysEvery)
		defer ticker.Stop()
		for {
			_, _, _ = h.get(time.Now())
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

type requestsCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	days int
	last *RequestReport
}

// getRequests godoc
// @Summary      Requests against use
// @Description  What each workload requests next to what it used over the last days (Prometheus, up to 14 days and today), a request that would fit, and the nodes that could go with it.
// @Tags         recommendations
// @Produce      json
// @Success      200  {object}  RequestReport
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /requests [get]
func (s *Server) getRequests(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	report, err := s.requestReport(c.Request.Context())
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, report)
}

func (s *Server) requestReport(ctx context.Context) (*RequestReport, error) {
	r, err := s.fitReport(ctx)
	if err != nil {
		return nil, err
	}
	r.Pools = []FittedPool{}
	if !r.Loading && r.Days > 0 {
		sized, _ := s.savingsNow()
		older := sized.fitted != nil && sized.fitSince != r.Since
		if older && sized.err == nil {
			s.startSavings(true) // more days were read since
		}
		r.PoolsPending = !errors.Is(sized.err, errNoKarpenter) && (older || sized.fitted == nil || sized.tooEarly())
		if !older {
			r.Pools = poolsThatFit(sized)
		}
	}
	return r, nil
}

// fitReport is requestReport without the NodePools, whose sizing needs it.
func (s *Server) fitReport(ctx context.Context) (*RequestReport, error) {
	if s.usageHistory == nil {
		return &RequestReport{Workloads: []WorkloadFit{}, Notes: []string{"What the workloads really use over days is not known: it needs Prometheus (PROMETHEUS_URL)."}}, nil
	}
	days, loading, usageErr := s.usageHistory.get(time.Now())
	c := &s.requests
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil || time.Since(c.at) >= requestsCacheTTL || c.days != knownDays(days) {
		// The result is shared, so one caller going away must not cut it short.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), costsTimeout)
		defer cancel()
		pods, err := s.k8sClient.ListPodContainers(ctx)
		if err != nil {
			return nil, err
		}
		nodes, err := s.buildTopologyNodes(ctx, costsMaxPods)
		if err != nil {
			return nil, err
		}
		if price := s.instancePricer(ctx); price != nil {
			attachTopologyCost(nodes, price)
		}
		c.last, c.at, c.days = buildRequests(pods, nodes, days, time.Now()), time.Now(), knownDays(days)
		c.last.Currency = recommender.Currency(s.config)
	}
	r := *c.last
	r.Loading = loading
	r.Notes = []string{}
	if usageErr != nil {
		r.Notes = append(r.Notes, "Not every day of use could be read: "+usageErr.Error())
	}
	return &r, nil
}

// podNameOf matches the pods a workload has had, by its type: a new version
// has other pods, and the use of the old ones counts too.
func podNameOf(workloadType, name string) *regexp.Regexp {
	switch workloadType {
	case "deployment":
		return regexp.MustCompile("^" + regexp.QuoteMeta(name) + "-[a-z0-9]{6,10}-[a-z0-9]{5}$")
	case "daemonset":
		return regexp.MustCompile("^" + regexp.QuoteMeta(name) + "-[a-z0-9]{5}$")
	}
	return nil // its pods keep their names
}

type workloadPods struct {
	first kubernetes.PodContainers
	pods  []kubernetes.PodContainers
}

func buildRequests(pods []kubernetes.PodContainers, nodes []TopologyNode, days []*usage.ContainerDay, now time.Time) *RequestReport {
	r := &RequestReport{Workloads: []WorkloadFit{}}
	covered := 0.0
	for ago, day := range days {
		c := coverage(day)
		if c == 0 {
			continue
		}
		covered += c
		end := now
		if ago > 0 {
			end = dayStart(now).AddDate(0, 0, 1-ago)
		}
		r.Since = end.Add(-time.Duration(c * float64(24*time.Hour))).UTC().Format(time.RFC3339)
	}
	r.Days = wholeDays(covered)
	workloads := map[string]*workloadPods{}
	for _, p := range pods {
		if p.WorkloadType == "job" {
			continue // each run can be another piece of work
		}
		key := p.Namespace + "/" + p.WorkloadType + "/" + p.WorkloadName
		if workloads[key] == nil {
			workloads[key] = &workloadPods{first: p}
		}
		workloads[key].pods = append(workloads[key].pods, p)
	}
	past := podsByNamespace(days)
	byNode := map[string]*TopologyNode{}
	for i := range nodes {
		byNode[nodes[i].Name] = &nodes[i]
	}
	// "namespace/pod" -> CPU, memory. Without the jobs, like attachKeeps: else a
	// node that could go already is counted for the suggestions while a job runs.
	jobs := withoutJobs(nodes)
	changes := maps.Clone(jobs)
	for _, w := range workloads {
		fit, enough := fitWorkload(w, past[w.first.Namespace], now)
		if !enough {
			r.TooNew++
			continue
		}
		if !fit.Lower && !fit.Raise {
			r.Fitting++
			continue
		}
		byName := map[string]ContainerFit{}
		for _, c := range fit.Containers {
			byName[c.Name] = c
		}
		for _, p := range w.pods {
			var d [2]float64
			for _, c := range p.Containers {
				f, ok := byName[c.Name]
				if !ok {
					continue
				}
				cpu, memory := f.CPU.Suggested-c.CPURequest, f.Memory.Suggested-c.MemoryRequestGiB
				d[0] += cpu
				d[1] += memory
				r.Less.CPU, r.More.CPU = r.Less.CPU+max(-cpu, 0), r.More.CPU+max(cpu, 0)
				r.Less.Memory, r.More.Memory = r.Less.Memory+max(-memory, 0), r.More.Memory+max(memory, 0)
			}
			changes[p.Namespace+"/"+p.Pod] = d
			fit.CPUChange += d[0]
			fit.MemoryChange += d[1]
			if n := byNode[p.Node]; n != nil && n.CostPerHour != nil && n.GPUCapacity == 0 && sized(n) {
				fit.RoomPerMonth -= (d[0]/n.CPUUsage.Allocatable + d[1]/n.MemoryUsage.Allocatable) / 2 * *n.CostPerHour * hoursPerMonth
			}
		}
		fit.RoomPerMonth = max(fit.RoomPerMonth, 0)
		r.CPUChange += fit.CPUChange
		r.MemoryChange += fit.MemoryChange
		r.Workloads = append(r.Workloads, fit)
	}
	sort.Slice(r.Workloads, func(i, j int) bool {
		a, b := r.Workloads[i], r.Workloads[j]
		if a.RoomPerMonth != b.RoomPerMonth {
			return a.RoomPerMonth > b.RoomPerMonth
		}
		return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
	})
	lasting, left := lastingNodes(nodes, now)
	r.NewNodes = left
	r.Nodes, r.SpareNow = nodesToSpare(lasting, jobs)
	_, r.SpareAfter = nodesToSpare(lasting, changes)
	r.SpareNow.Tight = tightFits(lasting, r.SpareNow.Names, jobs, changes)
	r.onNode = fitOnNodes(nodes, changes)
	return r
}

// wholeDays is what parts of days add up to: today is never a whole one.
func wholeDays(covered float64) int {
	return min(int(covered+1-wholeDay), usageDays)
}

func knownDays(days []*usage.ContainerDay) int {
	n := 0
	for _, day := range days {
		if len(day.Containers) > 0 {
			n++
		}
	}
	return n
}

// coverage is the part of a day with readings; a Prometheus that cannot say is
// taken at its word.
func coverage(day *usage.ContainerDay) float64 {
	if len(day.Containers) == 0 {
		return 0
	}
	if day.Coverage == 0 {
		return 1
	}
	return day.Coverage
}

type podReading struct {
	pod, container string
	day            int
	covered        float64 // of the day
	usage.PodUsage
}

func podsByNamespace(days []*usage.ContainerDay) map[string][]podReading {
	split := regexp.MustCompile(`^([^/]+)/([^/]+)/(.+)$`)
	out := map[string][]podReading{}
	for i, day := range days {
		for key, u := range day.Containers {
			if m := split.FindStringSubmatch(key); m != nil {
				out[m[1]] = append(out[m[1]], podReading{pod: m[2], container: m[3], day: i, covered: coverage(day), PodUsage: u})
			}
		}
	}
	return out
}

// fitWorkload compares a workload with its readings. enough is false with
// less than a day of them, or none for one of its containers.
func fitWorkload(w *workloadPods, past []podReading, now time.Time) (fit WorkloadFit, enough bool) {
	fit = WorkloadFit{Namespace: w.first.Namespace, Name: w.first.WorkloadName, Type: w.first.WorkloadType, Pods: len(w.pods)}
	names := map[string]bool{}
	old := false
	var order []string
	asks := map[string]kubernetes.Container{}
	for _, p := range w.pods {
		names[p.Pod] = true
		old = old || now.Sub(p.CreatedAt) >= minHistory
		for _, c := range p.Containers {
			have, ok := asks[c.Name]
			if !ok {
				order = append(order, c.Name)
				have = c
			}
			// During a rollout pods differ; the larger one is the safer base.
			have.CPURequest = max(have.CPURequest, c.CPURequest)
			have.MemoryRequestGiB = max(have.MemoryRequestGiB, c.MemoryRequestGiB)
			have.CPULimit, have.MemoryLimitGiB = max(have.CPULimit, c.CPULimit), max(have.MemoryLimitGiB, c.MemoryLimitGiB)
			have.OOMKilled = have.OOMKilled || c.OOMKilled
			asks[c.Name] = have
		}
	}
	like := podNameOf(w.first.WorkloadType, w.first.WorkloadName)
	if name := w.first.WorkloadName; w.first.Pod != name && kubernetes.WithoutPodSuffix(w.first.Pod) == name {
		like = cmp.Or(like, podNameOf("daemonset", name)) // an operator that makes one after the other
	}
	used := map[string]usage.PodUsage{}
	seen := map[int]float64{}
	for _, reading := range past {
		if _, ok := asks[reading.container]; !ok || (!names[reading.pod] && (like == nil || !like.MatchString(reading.pod))) {
			continue
		}
		u := used[reading.container]
		used[reading.container] = usage.PodUsage{CPUCores: max(u.CPUCores, reading.CPUCores), MemoryGiB: max(u.MemoryGiB, reading.MemoryGiB)}
		seen[reading.day] = reading.covered
		old = old || reading.day > 1 // yesterday can be an hour ago
	}
	covered := 0.0
	for _, c := range seen {
		covered += c
	}
	fit.Days = wholeDays(covered)
	if !old || len(used) < len(asks) {
		return fit, false
	}
	for _, name := range order {
		c, u := asks[name], used[name]
		f := ContainerFit{Name: name, OOMKilled: c.OOMKilled,
			CPU:    ResourceFit{Request: c.CPURequest, Limit: c.CPULimit, Used: u.CPUCores},
			Memory: ResourceFit{Request: c.MemoryRequestGiB, Limit: c.MemoryLimitGiB, Used: u.MemoryGiB},
		}
		f.NearLimit = c.MemoryLimitGiB > 0 && u.MemoryGiB >= c.MemoryLimitGiB*nearLimitShare
		f.CPU.Suggested = suggest(f.CPU, minCPURequest, minCPUChange, roundCPU)
		f.Memory.Suggested = suggest(f.Memory, minMemoryRequest, minMemoryChange, roundMemory)
		if c.OOMKilled {
			// It wanted more than was ever measured.
			f.Memory.Suggested = max(f.Memory.Suggested, f.Memory.Request)
			// With the request at the limit there is nothing to suggest, but it
			// still has too little.
			fit.Raise = fit.Raise || c.MemoryLimitGiB > 0
		}
		for _, x := range []ResourceFit{f.CPU, f.Memory} {
			fit.Lower = fit.Lower || x.Suggested < x.Request
			fit.Raise = fit.Raise || x.Suggested > x.Request
		}
		fit.Containers = append(fit.Containers, f)
	}
	return fit, true
}

// suggest is the use plus a margin, never above the limit, or the request
// itself when the change is small. A request is only raised when the use is
// above it: eating into the margin is fine.
func suggest(x ResourceFit, least, minChange float64, round func(float64) float64) float64 {
	want := max(round(x.Used*requestMargin), least)
	if x.Limit > 0 {
		want = min(want, x.Limit)
	}
	change := math.Abs(want - x.Request)
	if change < minChange || change < x.Request*minChangeShare || (want > x.Request && x.Used <= x.Request) {
		return x.Request
	}
	return want
}

func roundCPU(cores float64) float64 {
	step := 0.01
	if cores >= 1 {
		step = 0.1
	}
	return math.Round(math.Ceil(cores/step-1e-9)*step*1000) / 1000
}

func roundMemory(gib float64) float64 {
	step := 16.0 / 1024
	if gib >= 1 {
		step = 0.125
	}
	return math.Ceil(gib/step-1e-9) * step
}

func sized(n *TopologyNode) bool {
	return n.CPUUsage != nil && n.MemoryUsage != nil && n.CPUUsage.Allocatable > 0 && n.MemoryUsage.Allocatable > 0
}
