package api

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

func savingsExample() savingsInput {
	return savingsInput{
		costs:    &CostReport{UnusedVolumesPerMonth: 4, Namespaces: []NamespaceCost{{Name: "shop", UnusedVolumes: 2}, {Name: "ops", UnusedVolumes: 1}}},
		storage:  &StorageReport{Summary: StorageSummary{Oversized: 2, OversizedSavePerMonth: 3, GrowthDays: 5}},
		requests: &RequestReport{Days: 5, SpareNow: NodesToSpare{Nodes: 1, CostPerMonth: 40}, SpareAfter: NodesToSpare{Nodes: 2, CostPerMonth: 90}},
		attention: &AttentionReport{Items: []AttentionItem{
			{Kind: "gpu-quiet", Title: "The GPUs of node gpu-1 worked 2% of the last 24 hours", CostPerHour: 1, Path: "/gpu"},
			{Kind: "node-nearly-empty", Title: "Node batch-1 is nearly empty", CostPerHour: 0.1, Evidence: []string{"Its pods request 5% of the CPU.", "ci/controller only runs on nodes with team=ci."}, Path: "/node"},
			{Kind: "gpu-idle", Title: "No pod uses the GPUs of node gpu-2", CostPerHour: 0.5, Path: "/idle"},
			{Kind: "saving", Title: "not from here", CostPerHour: 9},
		}},
		pools: []recommender.NodePoolCapacityRecommendation{
			{NodePoolName: "web", HasRecommendation: true, CostSavings: 0.05, RecommendedNodes: 3, RecommendedInstanceTypes: []string{"m7g.large"}, CurrentInstanceTypes: []string{"m6g.large (4)"}, RiskReasons: []string{"Fewer nodes."}},
			{NodePoolName: "fine"},
			{NodePoolName: "tiny", HasRecommendation: true, CostSavings: 0.001, RecommendedInstanceTypes: []string{"t4g.small"}},
		},
		held: []HeldNode{{NodePool: "web", Why: kubernetes.HoldBudget}, {NodePool: "web", Why: kubernetes.HoldSpotOff}, {NodePool: "web"}, {NodePool: "other", Why: kubernetes.HoldBudget}},
	}
}

func TestDownloadsAreASaving(t *testing.T) {
	item := AttentionItem{Kind: "downloads", Title: "Pods that came and went in scan received 300 GB in a day", Evidence: []string{"1,200 pods."}, Path: "/costs", worth: 300}
	got := listSavings(savingsInput{attention: &AttentionReport{Items: []AttentionItem{item}}})
	if len(got) != 1 || got[0].Kind != "downloads" || got[0].PerMonth != 300 || !got[0].UpTo || got[0].OnlyIf == "" || len(got[0].Mind) != 2 || len(item.Evidence) != 1 {
		t.Fatalf("%+v", got)
	}
	wantAll(t, allSavingsText(&AllSavings{Savings: got}, "$", noLink), "up to $300 a month, if it came through a NAT gateway (not known, and in no cost of the cluster).")
	item.worth = 0 // no price of a NAT gateway
	if got := listSavings(savingsInput{attention: &AttentionReport{Items: []AttentionItem{item}}}); len(got) != 0 {
		t.Errorf("without a price: %+v", got)
	}
}

func TestListSavings(t *testing.T) {
	got := listSavings(savingsExample())
	want := []struct {
		kind  string
		month float64
		upTo  bool
	}{{"quiet-gpu", 730, true}, {"idle-gpu", 365, true}, {"empty-node", 73, true}, {"right-size", 50, false}, {"spare-node", 40, false}, {"cheaper-nodes", 36.5, false}, {"unused-volumes", 4, false}, {"large-volumes", 3, false}}
	if len(got) != len(want) {
		t.Fatalf("%d savings: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || !near(got[i].PerMonth, w.month) || got[i].UpTo != w.upTo || got[i].How == "" || len(got[i].Mind) == 0 || got[i].Path == "" {
			t.Errorf("%d: %+v, want %+v", i, got[i], w)
		}
	}
	if m := got[5].Mind; len(m) != 2 || m[1] != "Karpenter cannot move 1 of its 3 nodes now: see Disruptions." {
		t.Errorf("what stands in the way: %q", m)
	}
	if m := got[2].Mind; len(m) != 2 || m[0] != "ci/controller only runs on nodes with team=ci." {
		t.Errorf("what ties the pods to the node: %q", m)
	}
	if !strings.HasPrefix(got[2].How, "Change what ties its pods to it") {
		t.Errorf("a node whose pods cannot run elsewhere: %q", got[2].How)
	}
	if got[6].Title != "3 volumes no pod uses" {
		t.Errorf("volumes: %q", got[6].Title)
	}
	if got[7].Title != "2 volumes are far larger than their data" {
		t.Errorf("large volumes: %q", got[7].Title)
	}

	// Days that are still being read, or no node that could go, are no saving.
	in := savingsInput{requests: &RequestReport{Days: 5, Loading: true, SpareAfter: NodesToSpare{Nodes: 1, CostPerMonth: 50}}}
	if got := listSavings(in); len(got) != 0 {
		t.Errorf("while loading: %+v", got)
	}
	in.requests = &RequestReport{Days: 5, SpareNow: NodesToSpare{Nodes: 1, CostPerMonth: 50}, SpareAfter: NodesToSpare{Nodes: 1, CostPerMonth: 50}}
	if got := listSavings(in); len(got) != 1 || got[0].Kind != "spare-node" {
		t.Errorf("without a node more: %+v", got)
	}
}

// A node can be spare before any request changes, and what keeps it is said.
func TestSpareSaving(t *testing.T) {
	one := 1
	held := []HeldNode{
		{Name: "web-1.region.compute.internal", NodePool: "web", Holds: []kubernetes.NodeHold{{Kind: kubernetes.HoldBudget, Object: "shop/db", Covers: &one}, {Kind: kubernetes.HoldBudget, Object: "shop/cache"}, {Kind: kubernetes.HoldAnnotation, Object: "ci/job-1"}, {Kind: kubernetes.HoldPolicy}}},
		{Name: "web-2", NodePool: "web"},
		{Name: "web-3", NodePool: "web", Holds: []kubernetes.NodeHold{{Kind: kubernetes.HoldBlocked, Message: "why"}}},
	}
	in := savingsInput{held: held, requests: &RequestReport{Loading: true, SpareNow: NodesToSpare{Nodes: 4, CostPerMonth: 200, Names: []string{"web-1.region.compute.internal", "web-2", "web-3", "web-4"}}}}
	got := listSavings(in)
	if len(got) != 1 || got[0].Kind != "spare-node" || got[0].PerMonth != 200 || got[0].Title != "The pods of 4 nodes fit on the other nodes of their NodePools" {
		t.Fatalf("savings = %+v", got)
	}
	for i, want := range []string{
		"Node web-1 of NodePool web stays because of the disruption budgets shop/db (for 1 pod), shop/cache, and karpenter.sh/do-not-disrupt on ci/job-1, and its NodePool, which has consolidation off.",
		"Node web-2 of NodePool web: Karpenter named nothing lately that keeps it, so it may go by itself.",
		"Node web-3 of NodePool web stays because of something that blocks its disruption.",
		"Node web-4.",
	} {
		if got[0].Mind[i] != want {
			t.Errorf("%d: %q, want %q", i, got[0].Mind[i], want)
		}
	}
	if want := "Let the disruption budget of shop/cache, shop/db allow a pod to go, with one more replica if there is only one. Take karpenter.sh/do-not-disrupt off the pods that can move, or wait for them to end. Turn on consolidation in NodePool web. Karpenter then removes the nodes."; got[0].How != want {
		t.Errorf("how = %q", got[0].How)
	}
	makers := []HeldNode{{Name: "db-1", Holds: []kubernetes.NodeHold{
		{Kind: kubernetes.HoldBudget, Object: "shop/orders-primary", Maker: &kubernetes.BudgetMaker{Group: "postgresql.cnpg.io", Kind: "Cluster", Name: "orders"}},
		{Kind: kubernetes.HoldBudget, Object: "shop/cache", Maker: &kubernetes.BudgetMaker{Group: "example.com", Kind: "Cache", Name: "sessions"}},
	}}}
	wantAll(t, stepsToFree([]string{"db-1"}, makers), "set spec.enablePDB: false in the Cluster of CloudNativePG shop/orders:", "Change the disruption budget shop/cache in Cache sessions, whose operator")
	if how := spareSaving(NodesToSpare{Nodes: 1, Names: []string{"web-2"}}, held, true).How; how != "Let its pods move: Karpenter then removes the node." {
		t.Errorf("a node that nothing holds: %q", how)
	}
	// Karpenter only writes that it cannot swap a node after it found that it cannot remove it.
	refused := []HeldNode{{Name: "web-2", NodePool: "web", Why: kubernetes.HoldSpotOff, Holds: []kubernetes.NodeHold{{Kind: kubernetes.HoldSpotOff}}}, {Name: "web-3", NodePool: "web"}}
	alone := spareSaving(NodesToSpare{Nodes: 1, Names: []string{"web-2"}}, refused, true)
	if !alone.UpTo || !strings.HasPrefix(alone.How, "Find out what ties the pods to it") || alone.Mind[0] != "Node web-2 of NodePool web: Karpenter looked at it in the last hours and found that its pods need a new node in its place." {
		t.Errorf("a node Karpenter could not remove: %+v", alone)
	}
	if x := spareSaving(NodesToSpare{Nodes: 2, Names: []string{"web-2", "web-3"}}, refused, true); !x.UpTo || !strings.HasPrefix(x.How, "Let their pods move") {
		t.Errorf("one of two: %+v", x)
	}
	if x := spareSaving(NodesToSpare{Nodes: 1, Names: []string{"web-3"}}, refused, true); x.UpTo {
		t.Errorf("not looked at: %+v", x)
	}
	busy := []HeldNode{{Name: "web-2", NodePool: "web", Holds: []kubernetes.NodeHold{{Kind: kubernetes.HoldRestless, Object: "ci/poll"}, {Kind: kubernetes.HoldRestless, Object: "ci/sync"}}}}
	restless := spareSaving(NodesToSpare{Nodes: 1, Names: []string{"web-2"}}, busy, true)
	if !strings.HasPrefix(restless.How, "Shorten consolidateAfter in NodePool web to less than") || restless.Mind[0] != "Node web-2 of NodePool web stays because of the pods that start on it all the time (ci/poll, ci/sync), as Karpenter first waits for a while without a change." {
		t.Errorf("a node with a job every minute: %+v", restless)
	}
	// Right-sizing alone does not free a node that is held.
	in.requests = &RequestReport{Days: 5, SpareNow: NodesToSpare{Nodes: 1, Names: []string{"web-3"}}, SpareAfter: NodesToSpare{Nodes: 3, CostPerMonth: 150, Names: []string{"web-1.region.compute.internal", "web-2", "web-3"}}}
	if got := listSavings(in); len(got) != 1 || got[0].Kind != "right-size" || len(got[0].Mind) != 2 || !strings.HasPrefix(got[0].Mind[1], "Node web-1 of NodePool web stays because of ") {
		t.Errorf("right-size = %+v", got)
	}
	many := NodesToSpare{Nodes: 7, CostPerMonth: 9, Names: []string{"1", "2", "3", "4", "5", "6", "7"}}
	if m := spareSaving(many, nil, true).Mind; len(m) != maxNames+2 || m[maxNames] != "And 2 more." {
		t.Errorf("many nodes: %q", m)
	}
}

// Nobody removes a node of a node group by itself, so it is a saving of its own.
func TestGroupSaving(t *testing.T) {
	now := NodesToSpare{Nodes: 4, CostPerMonth: 190, Names: []string{"p", "w-1.region.compute.internal", "w-2", "x"}, Groups: []GroupToSpare{
		{Name: "extra", Nodes: 1, CostPerMonth: 30, Names: []string{"x"}},
		{Name: "workers", Nodes: 2, CostPerMonth: 100, Names: []string{"w-1.region.compute.internal", "w-2"}},
	}}
	got := listSavings(savingsInput{requests: &RequestReport{SpareNow: now}})
	if len(got) != 3 {
		t.Fatalf("savings = %+v", got)
	}
	if got[0].Title != "Node group workers could be 2 nodes smaller" || got[0].PerMonth != 100 || !strings.HasPrefix(got[0].Mind[0], "Counted without w-1, w-2.") {
		t.Errorf("workers = %+v", got[0])
	}
	if got[1].Title != "The pods of 1 node fit on the other nodes of its NodePool" || got[1].PerMonth != 60 || got[1].Mind[0] != "Node p." {
		t.Errorf("pool = %+v", got[1])
	}
	if got[2].Title != "Node group extra could be 1 node smaller" || strings.Contains(got[2].How, "Karpenter") {
		t.Errorf("extra = %+v", got[2])
	}
	if got := listSavings(savingsInput{costs: &CostReport{Spare: &now}}); len(got) != 3 {
		t.Errorf("without readings of use: %+v", got)
	}
	// A group is no saving when what pods use would not fit, and Karpenter's says so.
	less := NodesToSpare{Nodes: 1, CostPerMonth: 50, Names: []string{"w-2"}, Groups: []GroupToSpare{{Name: "workers", Nodes: 1, CostPerMonth: 50, Names: []string{"w-2"}}}}
	got = listSavings(savingsInput{requests: &RequestReport{Days: 5, SpareNow: now, SpareAfter: less}})
	if len(got) != 2 || !strings.HasSuffix(got[0].Mind[len(got[0].Mind)-1], "no node could go. See Requests.") || got[1].Title != "Node group workers could be 1 node smaller" || got[1].PerMonth != 50 {
		t.Errorf("with the use = %+v", got)
	}
	if got := listSavings(savingsInput{requests: &RequestReport{Loading: true, SpareNow: now}}); len(got) != 1 {
		t.Errorf("while the use is read = %+v", got)
	}
	// With smaller requests, only the group that gets smaller by them is named.
	after := now
	after.Nodes, after.CostPerMonth, after.Names = 5, 240, append([]string{"w-3"}, now.Names...)
	after.Groups = []GroupToSpare{now.Groups[0], {Name: "workers", Nodes: 3, CostPerMonth: 150, Names: []string{"w-1.region.compute.internal", "w-2", "w-3"}}}
	got = listSavings(savingsInput{requests: &RequestReport{Days: 5, SpareNow: now, SpareAfter: after}})
	i := slices.IndexFunc(got, func(x Saving) bool { return x.Kind == "right-size" })
	if i < 0 || got[i].PerMonth != 50 || len(got[i].Mind) != 2 || !strings.HasPrefix(got[i].Mind[1], "Node group workers is not Karpenter's") {
		t.Errorf("right-size = %+v", got)
	}
}

func TestAllSavingsText(t *testing.T) {
	r := &AllSavings{Savings: listSavings(savingsExample()), Pending: []string{"volume prices"}, Missing: []string{"cheaper nodes"}}
	wantAll(t, allSavingsText(r, "$", noLink), "do not add them up", "1. The GPUs of node gpu-1 worked 2% of the last 24 hours: up to $730 a month.", "4. Requests that fit what is used: $50 a month.",
		"See the change: /optimize/recommendations?pool=web", "Still being worked out: volume prices", "Could not be worked out: cheaper nodes.")
	wantAll(t, allSavingsText(&AllSavings{}, "$", noLink), "No saving found.")
	r.CostPerMonth, r.Recorded = 200, &CostPeriod{From: "2030-01-01", To: "2030-01-01", Days: 1, CostPerMonth: 3000}
	wantAll(t, allSavingsText(r, "$", noLink), "They are for the nodes of now, $200 a month. The cluster really ran at $3,000 a month over the 1 whole day recorded")
	gpu := &CostReport{CostSplit: CostSplit{CostPerMonth: 1000}, GPUPace: &GPUPace{Days: 7, CostPerMonth: 450, NowPerMonth: 900}}
	if gpu.atPace() != 550 || (&CostReport{}).atPace() != 0 {
		t.Errorf("at the hours of the GPU nodes: %v", gpu.atPace())
	}
	r.PaceCostPerMonth = gpu.atPace()
	wantAll(t, allSavingsText(r, "$", noLink), "in the last 7 days, the cluster costs $550 a month at today's prices. They are for the nodes of now")
}

func TestGetAllSavings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ask := func(s *Server) (int, AllSavings) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/v1/savings/all", nil)
		s.getAllSavings(c)
		var r AllSavings
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return w.Code, r
	}
	if code, _ := ask(&Server{}); code != 503 {
		t.Errorf("without a cluster: %d", code)
	}
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	code, r := ask(s)
	if code != 200 || r.Savings == nil || len(r.Savings) != 0 || r.CheckedAt == "" {
		t.Errorf("empty cluster: %d %+v", code, r)
	}
	if len(r.Missing) == 0 || r.Missing[len(r.Missing)-1] != "requests that fit" {
		t.Errorf("without Prometheus the requests are missing: %+v", r.Missing)
	}
	if _, again := ask(s); again.CheckedAt != r.CheckedAt {
		t.Error("asked again within the minute, it was built again")
	}
}
