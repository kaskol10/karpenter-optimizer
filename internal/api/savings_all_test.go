package api

import (
	"encoding/json"
	"net/http/httptest"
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

func TestListSavings(t *testing.T) {
	got := listSavings(savingsExample())
	want := []struct {
		kind  string
		month float64
		upTo  bool
	}{{"quiet-gpu", 730, true}, {"idle-gpu", 365, true}, {"empty-node", 73, true}, {"right-size", 50, false}, {"cheaper-nodes", 36.5, false}, {"unused-volumes", 4, false}, {"large-volumes", 3, false}}
	if len(got) != len(want) {
		t.Fatalf("%d savings: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || !near(got[i].PerMonth, w.month) || got[i].UpTo != w.upTo || got[i].How == "" || len(got[i].Mind) == 0 || got[i].Path == "" {
			t.Errorf("%d: %+v, want %+v", i, got[i], w)
		}
	}
	if m := got[4].Mind; len(m) != 2 || m[1] != "Karpenter cannot move 1 of its 3 nodes now: see Disruptions." {
		t.Errorf("what stands in the way: %q", m)
	}
	if m := got[2].Mind; len(m) != 2 || m[0] != "ci/controller only runs on nodes with team=ci." {
		t.Errorf("what ties the pods to the node: %q", m)
	}
	if got[5].Title != "3 volumes no pod uses" {
		t.Errorf("volumes: %q", got[5].Title)
	}
	if got[6].Title != "2 volumes are far larger than their data" {
		t.Errorf("large volumes: %q", got[6].Title)
	}

	// Days that are still being read, or no node that could go, are no saving.
	in := savingsInput{requests: &RequestReport{Days: 5, Loading: true, SpareAfter: NodesToSpare{Nodes: 1, CostPerMonth: 50}}}
	if got := listSavings(in); len(got) != 0 {
		t.Errorf("while loading: %+v", got)
	}
	in.requests = &RequestReport{Days: 5, SpareNow: NodesToSpare{Nodes: 1, CostPerMonth: 50}, SpareAfter: NodesToSpare{Nodes: 1, CostPerMonth: 50}}
	if got := listSavings(in); len(got) != 0 {
		t.Errorf("without a node more: %+v", got)
	}
}

func TestAllSavingsText(t *testing.T) {
	r := &AllSavings{Savings: listSavings(savingsExample()), Pending: []string{"volume prices"}, Missing: []string{"cheaper nodes"}}
	wantAll(t, allSavingsText(r, "$", noLink), "do not add them up", "1. The GPUs of node gpu-1 worked 2% of the last 24 hours: up to $730 a month.", "4. Requests that fit what is used: $50 a month.",
		"See the change: /optimize/recommendations?pool=web", "Still being worked out: volume prices", "Could not be worked out: cheaper nodes.")
	wantAll(t, allSavingsText(&AllSavings{}, "$", noLink), "No saving found.")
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
