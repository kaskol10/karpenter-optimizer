package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

func TestFittedPools(t *testing.T) {
	t.Parallel()
	pod := func(name, kind string, cpu, memory float64) TopologyPod {
		p := TopologyPod{Namespace: "shop", Name: name, WorkloadType: kind}
		p.Requests.CPUCores, p.Requests.MemoryGiB = cpu, memory
		return p
	}
	nodes := []TopologyNode{
		{Name: "a", Pods: []TopologyPod{pod("web", "deployment", 2, 1), pod("db", "statefulset", 0.1, 2), pod("agent", "daemonset", 0.5, 1), pod("run", "job", 1, 1)}},
		{Name: "unread", PodsUnknown: true},
	}
	onNode := fitOnNodes(nodes, map[string][2]float64{"shop/web": {-1.5, 0}, "shop/db": {0, 1}, "shop/agent": {-0.4, 0}, "shop/run": noRequest})
	usage := func(v float64) *kubernetes.NodeUsage { return &kubernetes.NodeUsage{Used: v, Allocatable: 4} }
	pools := []kubernetes.NodePoolInfo{{Name: "general", ActualNodes: []kubernetes.NodeInfo{{Name: "a", CPUUsage: usage(3.6), MemoryUsage: usage(5)}, {Name: "new", CPUUsage: usage(1), MemoryUsage: usage(1)}}}}
	got := fittedPools(pools, onNode)[0].ActualNodes
	if !near(got[0].CPUUsage.Used, 1.7) || !near(got[0].MemoryUsage.Used, 6) {
		t.Errorf("requests that fit: %v, %v", got[0].CPUUsage.Used, got[0].MemoryUsage.Used)
	}
	if p := got[0].Pods; p.DaemonSets != 1 || p.Others != 3 || !near(p.DaemonSetCPU, 0.1) || !near(p.LargestCPU, 1) || !near(p.LargestMemory, 3) {
		t.Errorf("its pods: %+v", p)
	}
	if got[1].CPUUsage.Used != 1 || pools[0].ActualNodes[0].CPUUsage.Used != 3.6 {
		t.Error("a node that came since, or the pool of now, was changed")
	}
	if _, ok := onNode["unread"]; ok {
		t.Error("a node whose pods are not known was changed")
	}
}

func TestPoolsThatFit(t *testing.T) {
	t.Parallel()
	rec := func(name string, now, then float64) recommender.NodePoolCapacityRecommendation {
		return recommender.NodePoolCapacityRecommendation{
			NodePoolName: name, CurrentNodes: 5, CurrentInstanceTypes: []string{"c7g.xlarge (5)"}, CurrentCost: now / hoursPerMonth, RecommendedCost: then / hoursPerMonth,
			CostSavings: (now - then) / hoursPerMonth, HasRecommendation: then < now, RecommendedNodes: 4, RecommendedInstanceTypes: []string{"m7g.xlarge"}, RiskReasons: []string{"Fewer nodes."},
		}
	}
	tight := rec("tight", 200, 200)
	tight.MorePods = &recommender.MorePods{InstanceType: "m7g.xlarge", Nodes: 3, Cost: 120.0 / hoursPerMonth, Pods: 64, MaxPods: 58}
	sized := savingsResult{
		recs:   []recommender.NodePoolCapacityRecommendation{rec("web", 300, 260), rec("tight", 200, 200), rec("low", 100, 60), rec("lower", 100, 60), rec("same", 100, 60)},
		fitted: []recommender.NodePoolCapacityRecommendation{rec("web", 300, 100), tight, rec("low", 100, 100), rec("lower", 100, 90), rec("same", 100, 60)},
	}
	pools := poolsThatFit(sized)
	if len(pools) != 2 || pools[0].Name != "web" || !near(pools[0].SavePerMonth, 200) || !near(pools[0].AlreadyPerMonth, 40) || pools[0].PodsPerNode != 0 {
		t.Fatalf("pools: %+v", pools)
	}
	if p := pools[1]; p.Name != "tight" || !near(p.SavePerMonth, 80) || p.ToNodes != 3 || p.PodsPerNode != 64 || p.MaxPods != 58 {
		t.Errorf("held back by the limit of pods: %+v", p)
	}

	in := savingsInput{pools: sized.recs, fitted: sized.fitted, requests: &RequestReport{Days: 7, Pools: pools}, held: []HeldNode{{NodePool: "web", Why: kubernetes.HoldBudget}}}
	mind := map[string]string{}
	for _, x := range listSavings(in) {
		mind[x.Title] = x.How + " " + strings.Join(x.Mind, " ")
	}
	for title, want := range map[string][]string{
		"Requests that fit, then other nodes for NodePool web":   {"4 × m7g.xlarge would have the CPU and memory", "instead of c7g.xlarge (5)", "20% of it needs no other requests", "Karpenter cannot move 1 of its 1 node"},
		"Requests that fit, then other nodes for NodePool tight": {"take 64 pods, more than the 58 it takes", "losing one takes 33% of the pool, now 20%"},
		"Cheaper nodes for NodePool low":                         {"with requests that fit, nothing would be left of it"},
		"Cheaper nodes for NodePool lower":                       {"25% of it would be left"},
	} {
		for _, w := range want {
			if !strings.Contains(mind[title], w) {
				t.Errorf("%s: no %q in %q", title, w, mind[title])
			}
		}
	}
	if strings.Contains(mind["Cheaper nodes for NodePool same"], "use more than they request") {
		t.Error("a saving that stays has a warning")
	}
	text := rightSizeText(&RequestReport{Days: 7, Pools: pools}, "", "", "$", func(p string) string { return p })
	if !slices.ContainsFunc(strings.Split(text, "\n"), func(l string) bool {
		return strings.Contains(l, "NodePool web") && strings.Contains(l, "$40.00 of it needs no other requests") || strings.Contains(l, "$40 of it needs no other requests")
	}) {
		t.Errorf("over MCP: %s", text)
	}
}
