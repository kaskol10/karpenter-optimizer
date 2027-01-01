package api

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

var requestsNow = time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)

func runningPod(workload, kind, pod string, age time.Duration, containers ...kubernetes.Container) kubernetes.PodContainers {
	return kubernetes.PodContainers{Namespace: "shop", Pod: pod, Node: "node", WorkloadName: workload, WorkloadType: kind, CreatedAt: requestsNow.Add(-age), Containers: containers}
}

func fitOf(t *testing.T, r *RequestReport, name string) WorkloadFit {
	t.Helper()
	for _, w := range r.Workloads {
		if w.Name == name {
			return w
		}
	}
	t.Fatalf("no %s in %+v", name, r.Workloads)
	return WorkloadFit{}
}

func TestSuggest(t *testing.T) {
	for name, tc := range map[string]struct {
		fit  ResourceFit
		want float64
	}{
		"far too much":              {ResourceFit{Request: 1, Used: 0.1}, 0.12},
		"close enough":              {ResourceFit{Request: 0.13, Used: 0.1}, 0.13},
		"eats into the margin":      {ResourceFit{Request: 1, Used: 0.95}, 1},
		"too little":                {ResourceFit{Request: 0.1, Used: 0.5}, 0.6},
		"nothing requested":         {ResourceFit{Used: 0.5}, 0.6},
		"never above the limit":     {ResourceFit{Request: 0.1, Limit: 0.5, Used: 0.5}, 0.5},
		"never nothing":             {ResourceFit{Request: 1}, 0.025},
		"more than a core, rounded": {ResourceFit{Request: 4, Used: 1.01}, 1.3},
	} {
		if got := suggest(tc.fit, minCPURequest, minCPUChange, roundCPU); !near(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if got := roundMemory(0.1); !near(got, 112.0/1024) {
		t.Errorf("roundMemory(0.1) = %v", got)
	}
	if got := roundMemory(1.01); !near(got, 1.125) {
		t.Errorf("roundMemory(1.01) = %v", got)
	}
}

func TestBuildRequests(t *testing.T) {
	const day = 24 * time.Hour
	ask := kubernetes.Container{Name: "app", CPURequest: 1, MemoryRequestGiB: 4}
	killed := ask
	killed.OOMKilled = true
	pods := []kubernetes.PodContainers{
		runningPod("web", "deployment", "web-6b9f7c5d4-aaaaa", time.Hour, ask), // new version, the old one counts
		runningPod("web", "deployment", "web-6b9f7c5d4-bbbbb", time.Hour, ask),
		runningPod("db", "statefulset", "db-0", 5*day, killed),
		runningPod("small", "statefulset", "small-0", 5*day, kubernetes.Container{Name: "app", CPURequest: 0.1}),
		runningPod("fine", "statefulset", "fine-0", 5*day, kubernetes.Container{Name: "app", CPURequest: 0.1, MemoryRequestGiB: 1}),
		runningPod("fresh", "statefulset", "fresh-0", time.Hour, ask),
		runningPod("unseen", "statefulset", "unseen-0", 5*day, ask, kubernetes.Container{Name: "side"}),
		runningPod("report", "job", "report-1-aaaaa", 5*day, ask),
	}
	days := []*usage.ContainerDay{
		{Coverage: 1, Containers: map[string]usage.PodUsage{
			"shop/web-6b9f7c5d4-aaaaa/app": {CPUCores: 0.05, MemoryGiB: 1},
			"shop/db-0/app":                {CPUCores: 0.1, MemoryGiB: 1},
			"shop/small-0/app":             {CPUCores: 0.5, MemoryGiB: 1},
			"shop/fine-0/app":              {CPUCores: 0.09, MemoryGiB: 0.9},
			"shop/fresh-0/app":             {CPUCores: 0.05, MemoryGiB: 1},
			"shop/unseen-0/app":            {CPUCores: 0.05, MemoryGiB: 1},
			"shop/report-1-aaaaa/app":      {CPUCores: 0.05, MemoryGiB: 1},
		}},
		{}, // a day that could not be read
		{Coverage: 1, Containers: map[string]usage.PodUsage{
			"shop/web-5c8d9f7b6-ccccc/app":    {CPUCores: 0.2, MemoryGiB: 2},
			"shop/web-admin-5c8d9f7b6-cc/app": {CPUCores: 9, MemoryGiB: 90}, // another workload
			"other/web-5c8d9f7b6-ccccc/app":   {CPUCores: 9, MemoryGiB: 90},
		}},
	}
	// The oldest day has only its last hours: its peak counts, the day does not.
	days = append(days, &usage.ContainerDay{Coverage: 0.25, Containers: map[string]usage.PodUsage{"shop/fine-0/app": {CPUCores: 0.1, MemoryGiB: 0.95}}})
	node := costNode("general", 100)
	r := buildRequests(pods, []TopologyNode{node}, days, requestsNow)
	if r.Fitting != 1 || r.TooNew != 2 || len(r.Workloads) != 3 || r.Days != 2 {
		t.Fatalf("report = %+v", r)
	}
	if r.Since != "2026-01-07T18:00:00Z" {
		t.Errorf("since = %s, want two days and a quarter ago", r.Since)
	}
	web := fitOf(t, r, "web")
	c := web.Containers[0]
	if web.Days != 2 || web.Pods != 2 || !web.Lower || web.Raise || !near(c.CPU.Used, 0.2) || !near(c.CPU.Suggested, 0.24) || !near(c.Memory.Suggested, 2.5) {
		t.Errorf("web = %+v", web)
	}
	// Two pods give back 0.76 of 10 cores and 1.5 of 100 GiB each, of a $100 node.
	if !near(r.More.CPU-r.Less.CPU, r.CPUChange) || !near(r.More.Memory-r.Less.Memory, r.MemoryChange) || r.Less.Memory < 3 || r.More.Memory <= 0 {
		t.Errorf("less %+v, more %+v, change %v and %v", r.Less, r.More, r.CPUChange, r.MemoryChange)
	}
	if !near(web.CPUChange, -1.52) || !near(web.MemoryChange, -3) || !near(web.RoomPerMonth, 2*(0.076+0.015)/2*100) {
		t.Errorf("web changes = %+v", web)
	}
	if db := fitOf(t, r, "db").Containers[0]; db.Memory.Suggested != 4 || !near(db.CPU.Suggested, 0.12) {
		t.Errorf("memory of a container that ran out of it was lowered: %+v", db)
	}
	if small := fitOf(t, r, "small"); small.Lower || !small.Raise || small.RoomPerMonth != 0 || !near(small.Containers[0].Memory.Suggested, 1.25) {
		t.Errorf("small = %+v", small)
	}
}

// The pods that are gone count for an operator that makes one after the other.
func TestBuildRequestsOnePodAfterTheOther(t *testing.T) {
	ask := kubernetes.Container{Name: "app", CPURequest: 1, MemoryRequestGiB: 4}
	day := func(pods ...string) *usage.ContainerDay {
		d := &usage.ContainerDay{Coverage: 1, Containers: map[string]usage.PodUsage{}}
		for _, pod := range pods {
			d.Containers["shop/"+pod+"/app"] = usage.PodUsage{CPUCores: 0.1, MemoryGiB: 1}
		}
		return d
	}
	pods := []kubernetes.PodContainers{
		runningPod("ci-runner", "pod", "ci-runner-x2x4z", time.Hour, ask),
		runningPod("orders-db", "pod", "orders-db-2", time.Hour, ask), // of a database cluster: not the pods of a Deployment named alike
	}
	r := buildRequests(pods, nil, []*usage.ContainerDay{{}, {}, day("ci-runner-b4b5c", "orders-db-b4b5c")}, requestsNow)
	if w := fitOf(t, r, "ci-runner"); w.Pods != 1 || w.Days != 1 || !w.Lower {
		t.Errorf("runners that are gone do not count: %+v", w)
	}
	if len(r.Workloads) != 1 {
		t.Errorf("got %+v", r.Workloads)
	}
}

// A container that ran out of memory at its limit has too little, also when its
// request is the limit and there is no better request to name.
func TestBuildRequestsMemoryLimit(t *testing.T) {
	const day = 24 * time.Hour
	full := kubernetes.Container{Name: "app", CPURequest: 0.1, MemoryRequestGiB: 1, MemoryLimitGiB: 1}
	killed := full
	killed.OOMKilled = true
	pods := []kubernetes.PodContainers{
		runningPod("killed", "statefulset", "killed-0", 5*day, killed),
		runningPod("near", "statefulset", "near-0", 5*day, full),
	}
	use := map[string]usage.PodUsage{"shop/killed-0/app": {CPUCores: 0.1, MemoryGiB: 0.99}, "shop/near-0/app": {CPUCores: 0.1, MemoryGiB: 0.99}}
	days := []*usage.ContainerDay{{Coverage: 1, Containers: use}, {Coverage: 1, Containers: use}, {Coverage: 1, Containers: use}}
	r := buildRequests(pods, []TopologyNode{costNode("general", 100)}, days, requestsNow)
	if len(r.Workloads) != 1 || r.Fitting != 1 {
		t.Fatalf("report = %+v", r)
	}
	if w := fitOf(t, r, "killed"); !w.Raise || w.Lower || !w.Containers[0].NearLimit || w.Containers[0].Memory.Suggested != 1 {
		t.Errorf("killed = %+v", w)
	}
}

// A node that could go already is not one that the suggestions free, also while a job runs.
func TestBuildRequestsLeavesJobsOut(t *testing.T) {
	job := costPod("shop", "report", 9.5, 1, nil)
	job.Name, job.WorkloadType = "report-1-aaaaa", "job"
	web := costPod("shop", "web", 1, 1, nil)
	web.Name, web.WorkloadType = "web-0", "statefulset"
	a, b := costNode("general", 100, web), costNode("general", 100, job)
	a.Name, b.Name = "a", "b"
	r := buildRequests(nil, []TopologyNode{a, b}, nil, requestsNow)
	if r.SpareNow.Nodes != 1 || r.SpareAfter.Nodes != 1 {
		t.Errorf("now %+v, after %+v, want one node in both", r.SpareNow, r.SpareAfter)
	}
}

func TestNodesToSpare(t *testing.T) {
	pod := func(name string, cpu float64, kind string) TopologyPod {
		p := costPod("shop", name, cpu, 10, nil)
		p.Name, p.WorkloadType = name, kind
		return p
	}
	a := costNode("general", 100, pod("a", 6, "deployment"), pod("agent-a", 1, "daemonset"))
	b := costNode("general", 100, pod("b", 6, "deployment"), pod("agent-b", 1, "daemonset"))
	if looked, spare := nodesToSpare([]TopologyNode{a, b}, nil); looked != 2 || spare.Nodes != 0 {
		t.Errorf("two nodes that are too full: %d, %+v", looked, spare)
	}
	smaller := map[string][2]float64{"shop/a": {-4, 0}}
	if _, spare := nodesToSpare([]TopologyNode{a, b}, smaller); spare.Nodes != 1 || len(spare.Names) != 1 || !near(spare.CostPerMonth, 100) {
		t.Errorf("with a smaller pod = %+v, want one node", spare)
	}
	for name, change := range map[string]func(*TopologyNode){
		"another zone":         func(n *TopologyNode) { n.Zone = "b" },
		"another pool":         func(n *TopologyNode) { n.NodePool = "batch" },
		"another architecture": func(n *TopologyNode) { n.Architecture = "arm64" },
		"takes no pods":        func(n *TopologyNode) { n.Unschedulable = true },
		"no pool":              func(n *TopologyNode) { n.NodePool = "" },
		"has a GPU":            func(n *TopologyNode) { n.GPUCapacity = 1 },
	} {
		other := b
		change(&other)
		if _, spare := nodesToSpare([]TopologyNode{a, other}, smaller); spare.Nodes != 0 {
			t.Errorf("%s: %+v", name, spare)
		}
	}
}

// Node groups of the provider are looked at too, and told apart from the pools.
func TestNodesToSpareNodeGroups(t *testing.T) {
	node := func(name, pool, group string) TopologyNode {
		n := costNode(pool, 100, costPod("shop", name, 1, 1, nil))
		n.Name, n.NodeGroup = name, group
		return n
	}
	// A NodePool and a node group with the same name do not mix.
	if looked, spare := nodesToSpare([]TopologyNode{node("a", "web", ""), node("b", "", "web")}, nil); looked != 2 || spare.Nodes != 0 {
		t.Errorf("same name: %d, %+v", looked, spare)
	}
	_, spare := nodesToSpare([]TopologyNode{node("a", "web", ""), node("b", "web", ""), node("c", "", "workers"), node("d", "", "workers"), node("e", "", "workers"), node("f", "", "")}, nil)
	if spare.Nodes != 3 || !near(spare.CostPerMonth, 300) || len(spare.Groups) != 1 {
		t.Fatalf("spare = %+v", spare)
	}
	if g := spare.Groups[0]; g.Name != "workers" || g.Nodes != 2 || !near(g.CostPerMonth, 200) || len(g.Names) != 2 {
		t.Errorf("group = %+v", g)
	}
}

// fakeDays answers with days by date, and counts what it is asked.
type fakeDays struct {
	days  map[string]*usage.ContainerDay
	fail  string // the date that fails
	asked map[string]int
}

func (f fakeDays) ContainerDay(_ context.Context, end time.Time, _ time.Duration) (*usage.ContainerDay, error) {
	date := end.Add(-time.Second).UTC().Format(usage.DayLayout)
	if f.asked != nil {
		f.asked[date]++
	}
	if f.fail == "always" || date == f.fail {
		return nil, errors.New("too slow")
	}
	if day := f.days[date]; day != nil {
		copied := *day
		return &copied, nil
	}
	return &usage.ContainerDay{}, nil
}

type fakeDayStore struct {
	days map[string]*usage.ContainerDay
	fail bool
}

func (f *fakeDayStore) Load(context.Context, string) (map[string]*usage.ContainerDay, error) {
	if f.fail {
		return nil, errors.New("down")
	}
	return maps.Clone(f.days), nil
}

func (f *fakeDayStore) Save(_ context.Context, date string, day *usage.ContainerDay, _ string) error {
	if f.fail {
		return errors.New("down")
	}
	f.days[date] = day
	return nil
}

func (f *fakeDayStore) Close() {}

func readAll(t *testing.T, h *usageHistory, now time.Time) ([]*usage.ContainerDay, error) {
	t.Helper()
	for i := 0; i < 200; i++ {
		_, _, _ = h.get(now)
		h.mu.Lock()
		done := !h.running
		h.mu.Unlock()
		if done { // what get said may be from before the read that it started
			days, _, err := h.get(now)
			return days, err
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("still loading")
	return nil, nil
}

func TestUsageHistory(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	day := &usage.ContainerDay{Containers: map[string]usage.PodUsage{"shop/web-1/app": {CPUCores: 1}}}
	prom := fakeDays{asked: map[string]int{}, days: map[string]*usage.ContainerDay{"2030-01-10": day, "2030-01-09": day, "2030-01-08": day}}
	h := &usageHistory{reader: prom}
	if _, loading, _ := h.get(now); !loading {
		t.Error("nothing is known yet")
	}
	days, err := readAll(t, h, now)
	if err != nil || knownDays(days) != 3 || days[0].Coverage != 0.5 {
		t.Errorf("%d days, today %+v, %v; it stops at the first empty one", knownDays(days), days[0], err)
	}
	if prom.asked["2030-01-07"] != 1 || prom.asked["2030-01-06"] != 0 {
		t.Errorf("asked for %v", prom.asked)
	}

	// After midnight the part read of yesterday counts until all of it is read.
	now = now.Add(13 * time.Hour)
	h.mu.Lock()
	h.running, h.readAt = true, now
	h.mu.Unlock()
	if days, _, _ := h.get(now); knownDays(days) != 3 || days[0].Containers != nil || days[1].Coverage != 0.5 {
		t.Errorf("after midnight: %+v", days)
	}
	h.mu.Lock()
	h.running = false
	h.mu.Unlock()
	if days, err := readAll(t, h, now); err != nil || days[1].Coverage != 0 || prom.asked["2030-01-10"] != 2 || prom.asked["2030-01-09"] != 1 {
		t.Errorf("yesterday %+v, asked for %v, %v; a day that is over is read once", days[1], prom.asked, err)
	}

	// A later failure keeps what is known, and says so.
	h.reader = fakeDays{fail: "always"}
	h.mu.Lock()
	h.readAt = now.Add(-usageDaysTTL - time.Minute)
	h.mu.Unlock()
	if days, err := readAll(t, h, now); err == nil || knownDays(days) != 3 {
		t.Errorf("%d days, %v", knownDays(days), err)
	}
}

func TestUsageHistoryKeepsDays(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	day := &usage.ContainerDay{Coverage: 1, Containers: map[string]usage.PodUsage{"shop/web-1/app": {CPUCores: 1}}}
	store := &fakeDayStore{days: map[string]*usage.ContainerDay{}}
	// Prometheus has two days, the store the ones before.
	for ago := 3; ago <= usageDays; ago++ {
		store.days[dateBefore(now, ago)] = day
	}
	prom := fakeDays{asked: map[string]int{}, days: map[string]*usage.ContainerDay{"2030-01-10": day, "2030-01-09": day, "2030-01-08": day}}
	days, err := readAll(t, &usageHistory{reader: prom, store: store}, now)
	if err != nil || knownDays(days) != usageDays+1 || len(prom.asked) != 3 || store.days["2030-01-09"] == nil {
		t.Errorf("%d days, asked for %v, %v", knownDays(days), prom.asked, err)
	}

	// The last week is enough to start with; a day of it is not.
	h := &usageHistory{over: maps.Clone(store.days), running: true}
	for ago := usageDaysFirst + 1; ago <= usageDays; ago++ {
		delete(h.over, dateBefore(now, ago))
	}
	if days, loading, _ := h.get(now); loading || knownDays(days) != usageDaysFirst {
		t.Errorf("with the last week: loading %v, %d days", loading, knownDays(days))
	}
	delete(h.over, dateBefore(now, usageDaysFirst))
	if _, loading, _ := h.get(now); !loading {
		t.Error("a day of the last week is missing")
	}

	// After a restart only today is read, and there is no waiting for it.
	prom.fail = "2030-01-10"
	h = &usageHistory{reader: prom, store: store}
	_, _ = readAll(t, h, now)
	h.mu.Lock()
	h.readAt = time.Time{}
	h.running = true // as while it reads for the first time
	h.mu.Unlock()
	if days, loading, _ := h.get(now); loading || knownDays(days) != usageDays || prom.asked["2030-01-09"] != 1 {
		t.Errorf("loading %v, %d days, asked for %v", loading, knownDays(days), prom.asked)
	}

	// Without its database it still works.
	prom.fail = ""
	if days, err := readAll(t, &usageHistory{reader: prom, store: &fakeDayStore{fail: true}}, now); err != nil || knownDays(days) != 3 {
		t.Errorf("without the store: %d days, %v", knownDays(days), err)
	}
}

func TestRequestReport(t *testing.T) {
	s := mcpTestServer(t)
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.recommender = nil
	r, err := s.requestReport(context.Background())
	if err != nil || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "PROMETHEUS_URL") {
		t.Fatalf("without Prometheus = %+v, %v", r, err)
	}
	s.usageHistory = &usageHistory{reader: fakeDays{fail: "always"}}
	if _, err := readAll(t, s.usageHistory, time.Now()); err == nil {
		t.Fatal("no error")
	}
	r, err = s.requestReport(context.Background())
	if err != nil || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "too slow") {
		t.Errorf("with a failing Prometheus = %+v, %v", r, err)
	}
}

// A peak from before the last week still counts.
func TestBuildRequestsPeakOfTheWeekBefore(t *testing.T) {
	pod := kubernetes.PodContainers{Namespace: "shop", Pod: "db-0", WorkloadType: "statefulset", WorkloadName: "db",
		CreatedAt: requestsNow.AddDate(0, -1, 0), Containers: []kubernetes.Container{{Name: "db", MemoryRequestGiB: 12, MemoryLimitGiB: 12}}}
	days := make([]*usage.ContainerDay, usageDays+1)
	for ago := range days {
		gib := 2.0
		if ago == 9 {
			gib = 5
		}
		days[ago] = &usage.ContainerDay{Coverage: 1, Containers: map[string]usage.PodUsage{"shop/db-0/db": {MemoryGiB: gib}}}
	}
	r := buildRequests([]kubernetes.PodContainers{pod}, nil, days, requestsNow)
	if r.Days != usageDays || len(r.Workloads) != 1 || r.Workloads[0].Containers[0].Memory.Suggested != 6 {
		t.Errorf("report = %+v, want 6 GiB from the 5 GiB of nine days ago", r)
	}
}

// Nodes sized from fewer days than the report has are not shown, and sized again.
func TestRequestReportSizesAgain(t *testing.T) {
	s := mcpTestServer(t)
	s.karpenterDetected = true
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	day := &usage.ContainerDay{Coverage: 1, Containers: map[string]usage.PodUsage{"shop/web-1/app": {CPUCores: 1}}}
	days := map[string]*usage.ContainerDay{}
	for ago := range 9 {
		days[dateBefore(time.Now(), ago)] = day
	}
	s.usageHistory = &usageHistory{reader: fakeDays{days: days}}
	if _, err := readAll(t, s.usageHistory, time.Now()); err != nil {
		t.Fatal(err)
	}
	full, err := s.fitReport(context.Background())
	if err != nil || full.Since == "" {
		t.Fatalf("%+v, %v", full, err)
	}
	pool := recommender.NodePoolCapacityRecommendation{NodePoolName: "a", CurrentNodes: 6, CurrentCost: 1, HasRecommendation: true,
		RecommendedNodes: 3, RecommendedInstanceTypes: []string{"m6g.xlarge"}, RecommendedCost: 0.5}
	sized := func(since string) savingsResult {
		return savingsResult{fitted: []recommender.NodePoolCapacityRecommendation{pool}, fitSince: since, asOf: time.Now()}
	}
	s.savings.mu.Lock()
	s.savings.size = func(context.Context) (savingsResult, error) { return sized(full.Since), nil }
	s.savings.last = sized("2020-01-01T00:00:00Z")
	s.savings.mu.Unlock()
	if r, err := s.requestReport(context.Background()); err != nil || len(r.Pools) != 0 || !r.PoolsPending {
		t.Errorf("from fewer days: pools %+v, pending %v, %v", r.Pools, r.PoolsPending, err)
	}
	eventually(t, "a sizing from all days", func() bool {
		r, err := s.requestReport(context.Background())
		return err == nil && len(r.Pools) == 1 && !r.PoolsPending
	})
}
