package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/alerts"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/litellm"
	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/recommender"
)

var attentionNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) string { return attentionNow.Add(-d).Format(time.RFC3339) }

func of[T any](v T) *T { return &v }

func ids(items []AttentionItem) []string {
	out := []string{}
	for _, i := range items {
		out = append(out, i.ID)
	}
	return out
}

func TestBuildAttentionRanksAndExplains(t *testing.T) {
	in := attentionInput{
		now:      attentionNow,
		currency: "$",
		nodes: []kubernetes.NodeInfo{
			{Name: "ok"},
			{Name: "down", NotReady: &kubernetes.NodeNotReady{Since: ago(4 * time.Hour), Reason: "NodeStatusUnknown"}},
			{Name: "gpu", GPUCapacity: 4, InstanceType: "g5.12xlarge", CreationTime: ago(2 * time.Hour)},
			{Name: "gpu-new", GPUCapacity: 1, CreationTime: ago(time.Minute)},
			{Name: "gpu-used", GPUCapacity: 1, GPUAllocated: 1, CreationTime: ago(2 * time.Hour)},
		},
		deadPods: map[string][]kubernetes.PodInfo{"down": {
			{Namespace: "shop", WorkloadName: "db", WorkloadType: "statefulset", Phase: "Running"},
			{Namespace: "shop", WorkloadName: "db", WorkloadType: "statefulset", Phase: "Running"},
			{Namespace: "shop", WorkloadName: "web", WorkloadType: "deployment", Phase: "Running"},
			{Namespace: "shop", WorkloadName: "old-job", WorkloadType: "pod", Phase: "Succeeded"},
			{Namespace: "kube-system", WorkloadName: "agent", WorkloadType: "daemonset", Phase: "Running"},
		}},
		pending: []kubernetes.PendingPod{
			{Namespace: "shop", Name: "web-1", WorkloadName: "web", Since: attentionNow.Add(-time.Hour), Reason: "Unschedulable", Message: "0/3 nodes are available: 3 Insufficient cpu."},
			{Namespace: "shop", Name: "api-1", WorkloadName: "api", Since: attentionNow.Add(-2 * time.Hour), Reason: "Unschedulable", Message: "0/3 nodes are available: 3 Insufficient cpu."},
			{Namespace: "shop", Name: "web-2", Since: attentionNow.Add(-time.Minute), Reason: "Unschedulable"},
			{Namespace: "shop", Name: "db-0", NodeName: "ok", Since: attentionNow.Add(-time.Hour), Reason: "ContainerCreating"},
		},
		disruptions: []kubernetes.NodeDisruptionInfo{
			{NodeName: "stuck", IsBlocked: true, NodeStillExists: true, InstanceType: "m5.large", FirstSeen: ago(time.Hour), BlockingPDBDetails: []kubernetes.PDBBlockingInfo{{PDBName: "shop/web"}}},
			{NodeName: "down", IsBlocked: true, NodeStillExists: true},
			{NodeName: "moving", NodeStillExists: true},
		},
		serving: []llmhealth.PodHealth{
			{Namespace: "llm", Name: "a", Online: true, Waiting: 3},
			{Namespace: "llm", Name: "b", Model: "model-b", Online: true, KVCachePercent: of(91.0), PreemptionsRecent: of(int64(1))},
			{Namespace: "llm", Name: "c", Error: "connection refused"},
		},
		gateway: &litellm.GatewayHealth{Online: true, Pods: 2, Recent: &litellm.RecentTraffic{Minutes: 60, ErrorRatePct: of(7.5), FailedRequests: 75, TotalRequests: 1000}},
		firing: []alerts.FiringAlert{
			{ID: alerts.CondServingOffline, Title: "Serving pod offline", Severity: alerts.SeverityCritical, Since: attentionNow},
			{ID: alerts.CondCostSpike, Title: "Cluster cost spike", Severity: alerts.SeverityWarning, Since: attentionNow},
		},
		savings: []recommender.NodePoolCapacityRecommendation{
			{NodePoolName: "fine"},
			{NodePoolName: "big", HasRecommendation: true, RecommendedNodes: 5, RecommendedInstanceTypes: []string{"m6g.xlarge"}, CurrentInstanceTypes: []string{"m5.xlarge (7)"},
				CurrentCPUUsed: 4, CurrentCPUCapacity: 10, CurrentMemoryUsed: 5, CurrentMemoryCapacity: 10, CostSavings: 0.1, CostSavingsPercent: 23, Risk: "low"},
		},
		price: func(instanceType, _ string) (float64, string, bool) {
			return map[string]float64{"g5.12xlarge": 5, "m5.large": 0.1}[instanceType], "aws-pricing-api", true
		},
	}
	items := buildAttention(in)
	want := []string{
		"node-down/down", "serving-offline/llm/c",
		"pods-pending/ContainerCreating", "pods-pending/Unschedulable", "drain-blocked/stuck", "serving-pressure/llm/b", "gateway", "alert/cost_spike",
		"gpu-idle/gpu", "saving/big",
	}
	if got := ids(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("items =\n%v\nwant\n%v", got, want)
	}
	text := func(id string) string {
		for _, i := range items {
			if i.ID == id {
				return i.Title + " | " + strings.Join(i.Evidence, " ") + " | " + i.Path
			}
		}
		return ""
	}
	for id, parts := range map[string][]string{
		"node-down/down":             {"stopped reporting", "another node: shop/web.", "comes back: shop/db.", "pods of 1 other workload.", "node=down"},
		"pods-pending/Unschedulable": {"No node takes 1 pod", "shop/api-1", "Insufficient cpu"},
		"drain-blocked/stuck":        {"shop/web", "$0.10 an hour"},
		"serving-pressure/llm/b":     {"model-b (llm/b)", "91% full", "1 preemption", "pod=llm%2Fb"},
		"gateway":                    {"7.5%", "75 of 1000"},
		"gpu-idle/gpu":               {"4 GPUs", "$5.00 an hour"},
		"saving/big":                 {"$73 less a month (23%)", "40% of the CPU and 50% of the memory", "5 × m6g.xlarge", "Risk: low", "pool=big"},
	} {
		for _, part := range parts {
			if !strings.Contains(text(id), part) {
				t.Errorf("%s = %q, missing %q", id, text(id), part)
			}
		}
	}
	if items[len(items)-1].Basis != basisEstimated || items[0].Basis != basisMeasured {
		t.Error("a saving is an estimate, a node that is down is not")
	}
}

func TestQuietGPUItems(t *testing.T) {
	node := func(name string, age time.Duration, pods int) kubernetes.NodeInfo {
		return kubernetes.NodeInfo{Name: name, GPUCapacity: 2, GPUPods: pods, InstanceType: "gpu", CreationTime: ago(age)}
	}
	leaving := node("leaving", 48*time.Hour, 1)
	leaving.LeavingSince = ago(time.Hour)
	unknown := node("unknown", 48*time.Hour, 1)
	unknown.PodsUnknown = true
	in := attentionInput{
		now: attentionNow, currency: "$",
		nodes: []kubernetes.NodeInfo{
			node("quiet", 48*time.Hour, 3), node("busy", 48*time.Hour, 1), node("new", 2*time.Hour, 1),
			node("empty", 48*time.Hour, 0), node("unmeasured", 48*time.Hour, 1), leaving, unknown,
		},
		gpuBusy: map[string]float64{"quiet": 0.2, "busy": 60, "new": 0, "empty": 0, "leaving": 0, "unknown": 0},
		price:   func(string, string) (float64, string, bool) { return 2, "", true },
	}
	items := quietGPUItems(in, map[string]bool{})
	if len(items) != 1 || items[0].Title != "The GPUs of node quiet worked less than 1% of the last 24 hours" || items[0].CostPerHour != 2 || items[0].Severity != severitySaving {
		t.Fatalf("items = %+v", items)
	}
	text := strings.Join(items[0].Evidence, " ")
	for _, part := range []string{"$2.00 an hour, about $1,460 if it runs all month", "Held by 3 pods.", "One day says little"} {
		if !strings.Contains(text, part) {
			t.Errorf("evidence %q misses %q", text, part)
		}
	}

	// Several nodes are one item, and a missing price is not a price of zero.
	in.nodes = append(in.nodes, node("slow", 30*time.Hour, 1))
	in.gpuBusy["slow"] = 3.4
	in.price = nil
	items = quietGPUItems(in, map[string]bool{})
	if len(items) != 1 || items[0].Title != "The GPUs of 2 nodes hardly worked in the last 24 hours" || items[0].CostPerHour != 0 {
		t.Fatalf("items = %+v", items)
	}
	if got := items[0].Evidence[0]; got != "How much of the time they worked: quiet (less than 1%), slow (3%)." || strings.Contains(strings.Join(items[0].Evidence, " "), "$") {
		t.Errorf("evidence = %q", items[0].Evidence)
	}
	if got := quietGPUItems(in, map[string]bool{"quiet": true, "slow": true}); got != nil {
		t.Errorf("nodes that are down: %+v", got)
	}
}

func TestGatewayItemsNameTheModel(t *testing.T) {
	model := func(name string, failed, total int64) litellm.RecentModel {
		rate := float64(failed) / float64(total) * 100
		return litellm.RecentModel{Model: name, FailedRequests: failed, TotalRequests: total, ErrorRatePct: &rate}
	}
	gateway := func(failed, total int64, models ...litellm.RecentModel) string {
		rate := float64(failed) / float64(total) * 100
		all := 99.0 // since the pods started: says nothing about now
		items := gatewayItems(attentionInput{gateway: &litellm.GatewayHealth{
			Online: true, ErrorRatePct: &all, Recent: &litellm.RecentTraffic{Minutes: 60, FailedRequests: failed, TotalRequests: total, ErrorRatePct: &rate, Models: models},
		}})
		if len(items) == 0 {
			return ""
		}
		return items[0].Title + " | " + strings.Join(items[0].Evidence, " ")
	}
	for name, c := range map[string]struct{ got, want string }{
		"one model": {
			gateway(130, 1000, model("chat", 1, 700), model("video", 120, 200), model("small", 5, 10)),
			"60.0% of the requests to video failed | 120 of 200 in the last hour. small: 5 of 10 failed. Everything else: 5 of 790 failed.",
		},
		"no model stands out": {
			gateway(100, 1000, model("a", 40, 200), model("b", 30, 200), model("c", 2, 300)),
			"10.0% of the gateway's requests failed | 100 of 1000 in the last hour. a: 40 of 200 failed. b: 30 of 200 failed. Everything else: 30 of 600 failed.",
		},
		"not by model": {gateway(100, 1000), "10.0% of the gateway's requests failed | 100 of 1000 in the last hour."},
		"only model":   {gateway(20, 100, model("a", 20, 100)), "20.0% of the requests to a failed | 20 of 100 in the last hour."},
		"few failures": {gateway(10, 1000, model("a", 9, 10)), ""},
		"a quiet hour": {gateway(2, 4, model("a", 2, 4)), ""},
	} {
		if c.got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, c.got, c.want)
		}
	}
}

func TestGatewayFailuresNeedARecentCount(t *testing.T) {
	all := 60.0
	if items := gatewayItems(attentionInput{gateway: &litellm.GatewayHealth{Online: true, FailedRequests: 600, TotalRequests: 1000, ErrorRatePct: &all}}); len(items) != 0 {
		t.Errorf("old failures are reported: %+v", items)
	}
	if got := recentText(12); got != "12 minutes" {
		t.Errorf("got %q", got)
	}
}

func TestGatewayWithoutMetricsIsNotDown(t *testing.T) {
	if items := gatewayItems(attentionInput{gateway: &litellm.GatewayHealth{Pods: 1, MetricsOff: "no metrics"}}); len(items) != 0 {
		t.Errorf("a gateway without metrics is reported: %+v", items)
	}
	items := gatewayItems(attentionInput{gateway: &litellm.GatewayHealth{Pods: 1, Error: "no LiteLLM replica reachable"}})
	if len(items) != 1 || items[0].Severity != severityCritical {
		t.Errorf("a gateway that does not answer is not critical: %+v", items)
	}
}

func TestServingStartingOrOutOfReach(t *testing.T) {
	ready := func(name string) llmhealth.PodHealth {
		return llmhealth.PodHealth{Namespace: "llm", Name: name, Error: "unreachable", KubernetesReady: true}
	}
	loading := llmhealth.PodHealth{Namespace: "llm", Name: "loading", Error: "unreachable", StartingSince: "2026-01-02T03:00:00Z"}
	down := llmhealth.PodHealth{Namespace: "llm", Name: "down", Error: "unreachable"}
	up := llmhealth.PodHealth{Namespace: "llm", Name: "up", Online: true}
	for name, c := range map[string]struct {
		pods []llmhealth.PodHealth
		want string
	}{
		"all ready, none reached": {[]llmhealth.PodHealth{ready("a"), ready("b"), loading}, "serving-unreachable serving-starting"},
		// Others answer, or one is really down: then it is about the server.
		"one is reached": {[]llmhealth.PodHealth{ready("a"), up}, "serving-offline/llm/a"},
		"one is down":    {[]llmhealth.PodHealth{ready("a"), down}, "serving-offline/llm/a serving-offline/llm/down"},
		"only loading":   {[]llmhealth.PodHealth{loading, up}, "serving-starting"},
	} {
		items := buildAttention(attentionInput{now: attentionNow, serving: c.pods, firing: []alerts.FiringAlert{{ID: alerts.CondServingOffline, Title: "Serving pod offline"}}})
		if got := strings.Join(ids(items), " "); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		for _, i := range items {
			if critical := i.Kind == "serving-offline"; critical != (i.Severity == severityCritical) {
				t.Errorf("%s: %s is %s", name, i.ID, i.Severity)
			}
		}
	}
	items := servingItems(attentionInput{serving: []llmhealth.PodHealth{ready("a"), ready("b"), loading}})
	if items[0].Title != "This app cannot reach any of the 2 model servers that are ready" || items[1].Title != "1 model server is still starting" || items[1].Since != loading.StartingSince {
		t.Errorf("items = %+v", items)
	}
	items = gatewayItems(attentionInput{gateway: &litellm.GatewayHealth{Pods: 1, Error: "no LiteLLM replica reachable", KubernetesReady: true}})
	if len(items) != 1 || items[0].Severity != severityWarning || !strings.Contains(items[0].Title, "which is ready") {
		t.Errorf("gateway = %+v", items)
	}
}

func TestBuildAttentionEmpty(t *testing.T) {
	items := buildAttention(attentionInput{now: attentionNow, gateway: &litellm.GatewayHealth{AuthError: "401"}})
	if items == nil || len(items) != 0 {
		t.Errorf("items = %v, want an empty list (JSON [], not null)", items)
	}
}

func TestAttentionEndpoint(t *testing.T) {
	servingCacheMu.Lock()
	servingCachePods = nil
	servingCacheMu.Unlock()
	gatewayCacheMu.Lock()
	gatewayCacheOK = false
	gatewayCacheMu.Unlock()

	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-1", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes"}}},
		},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-2"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	))
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/attention", nil))
	var got AttentionReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if !reflect.DeepEqual(ids(got.Items), []string{"pods-pending/Unschedulable"}) {
		t.Errorf("items = %v", ids(got.Items))
	}
	if len(got.Checks) < 3 || !got.Checks[0].OK || got.CheckedAt == "" {
		t.Errorf("checks = %+v", got.Checks)
	}
	if again := s.attentionReport(context.Background()); again.CheckedAt != got.CheckedAt {
		t.Error("the report was built twice within its cache time")
	}
}

func TestSavingsNeedsKarpenter(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	if res, running := s.savingsNow(); running || res.err == nil {
		t.Errorf("savingsNow = %+v, %v", res, running)
	}
	if _, err := s.savingsWait(context.Background(), true); err == nil {
		t.Error("savingsWait without Karpenter must fail")
	}
}

func TestSavingsCacheReusesAndForces(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = true
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.savings.last = savingsResult{recs: []recommender.NodePoolCapacityRecommendation{{NodePoolName: "a"}}, asOf: time.Now()}
	if res, running := s.savingsNow(); running || len(res.recs) != 1 {
		t.Errorf("a fresh sizing was not reused: %+v, running %v", res, running)
	}
	// Too old to show; the new run is already going (done is set by hand, so
	// nothing reaches for a cluster).
	s.savings.last.asOf = time.Now().Add(-2 * time.Hour)
	s.savings.done = make(chan struct{})
	if res, running := s.savingsNow(); !running || res.recs != nil {
		t.Errorf("a two-hour-old sizing: %+v, running %v", res, running)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.savingsWait(ctx, false); err == nil {
		t.Error("a caller that gives up must not get a stale answer")
	}
}

func TestShortNodeAndSentence(t *testing.T) {
	for in, want := range map[string]string{
		"ip-10-0-0-1.eu-west-1.compute.internal": "ip-10-0-0-1", "gpu-1.example.com": "gpu-1.example.com", "node": "node",
	} {
		if got := shortNode(in); got != want {
			t.Errorf("shortNode(%q) = %q, want %q", in, got, want)
		}
	}
	if sentence("no replica.") != "No replica." || sentence(" ") != "" {
		t.Error("sentence")
	}
}
