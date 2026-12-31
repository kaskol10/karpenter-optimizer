package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/litellm"
	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/placementhistory"
	"github.com/karpenter-optimizer/internal/recommender"
)

const mcpTestToken = "test-token"

type withToken string

func (t withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(t))
	// As nginx sends it: to localhost, with the public name.
	r.Host = "karpenter-optimizer.example.com"
	return http.DefaultTransport.RoundTrip(r)
}

func mcpTestSession(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	web := httptest.NewServer(s.router)
	t.Cleanup(web.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: web.URL + "/mcp", HTTPClient: &http.Client{Transport: withToken(mcpTestToken)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func mcpTestServer(t *testing.T) *Server {
	t.Helper()
	s := NewServer(&config.Config{
		APIPort: "8080", KubeconfigPath: "/nonexistent/kubeconfig-test",
		MCPAuthToken: mcpTestToken, PublicURL: "https://karpenter-optimizer.example.com/",
	})
	t.Cleanup(s.Close)
	return s
}

func ask(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d content parts", tool, len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func wantAll(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("missing %q in:\n%s", p, text)
		}
	}
}

func TestMCPNeedsItsOwnToken(t *testing.T) {
	post := func(s *Server, token string) int {
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, r)
		return w.Code
	}
	off := setupTestServer()
	defer off.Close()
	if code := post(off, mcpTestToken); code != http.StatusNotFound {
		t.Errorf("without MCP_AUTH_TOKEN: %d", code)
	}
	on := mcpTestServer(t)
	on.config.APIAuthToken = "api-token"
	for token, want := range map[string]int{"": 401, "wrong": 401, "api-token": 401, mcpTestToken: 200} {
		if code := post(on, token); code != want {
			t.Errorf("token %q: %d, want %d", token, code, want)
		}
	}
}

func TestMCPTools(t *testing.T) {
	s := mcpTestServer(t)
	session := mcpTestSession(t, s)
	list, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tool := range list.Tools {
		got = append(got, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
	}
	sort.Strings(got)
	if want := "can_it_fit explain_costs explain_node explain_storage find_savings inference_status right_size what_changed whats_wrong"; strings.Join(got, " ") != want {
		t.Errorf("tools = %v", got)
	}

	if text, failed := ask(t, session, "whats_wrong", nil); !failed || !strings.Contains(text, "not connected") {
		t.Errorf("without a cluster: %q, failed %v", text, failed)
	}
	quantity := corev1.ResourceList{"cpu": resource.MustParse("4"), "memory": resource.MustParse("16Gi")}
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "node-1", Labels: map[string]string{"node.kubernetes.io/instance-type": "m6i.xlarge"}},
			Status:     corev1.NodeStatus{Capacity: quantity, Allocatable: quantity, Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-1"},
			Spec: corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{
				Name: "web", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1"), "memory": resource.MustParse("2Gi")}},
			}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
	))
	text, _ := ask(t, session, "whats_wrong", nil)
	wantAll(t, text, "Nothing needs attention", "Nodes, Pods waiting to start")
	text, _ = ask(t, session, "explain_node", map[string]any{"node": "node-1"})
	wantAll(t, text, "m6i.xlarge", "Nothing found wrong", "shop/web-1: 1.00 cores, 2.0 GiB", "https://karpenter-optimizer.example.com/cluster/topology?node=node-1")
	text, _ = ask(t, session, "can_it_fit", map[string]any{"cpu": 1, "memory_gib": 2, "replicas": 3})
	wantAll(t, text, "Yes. There is room for 3 pods", ": 3\n")
	// With or without a price for the node: that depends on the network.
	text, _ = ask(t, session, "explain_costs", nil)
	wantAll(t, text, "price")
	text, _ = ask(t, session, "right_size", nil)
	wantAll(t, text, "needs Prometheus", "no whole day of measured use")
	text, _ = ask(t, session, "explain_storage", nil)
	wantAll(t, text, "needs Prometheus", "no volumes with a disk", "/cluster/storage")
	text, _ = ask(t, session, "inference_status", nil)
	wantAll(t, text, "No vLLM or SGLang server runs")
	// Without Karpenter there are still other savings to look for.
	text, _ = ask(t, session, "find_savings", nil)
	wantAll(t, text, "No saving found.", "NodePools were not compared")
	for tool, args := range map[string]map[string]any{
		"explain_node": {"node": "other"},
		"can_it_fit":   {"replicas": 2},
		"find_savings": {"nodepool": "web"}, // no Karpenter
	} {
		if text, failed := ask(t, session, tool, args); !failed {
			t.Errorf("%s %v answered %q", tool, args, text)
		}
	}
}

func noLink(p string) string { return p }

func TestWhatsWrongText(t *testing.T) {
	r := &AttentionReport{CheckedAt: "2026-01-02T03:04:05Z", Checks: []AttentionCheck{{Name: "nodes", OK: true}, {Name: "model servers", Note: "timed out"}}}
	for range mcpMaxLines + 2 {
		r.Items = append(r.Items, AttentionItem{Severity: "critical", Basis: "measured", Title: "node-1 is down", Since: "2026-01-02T04:00:00+01:00", Evidence: []string{"3 pods are stuck."}, Action: "Open the node", Path: "/x"})
	}
	wantAll(t, whatsWrongText(r, noLink), "1. [critical, measured] node-1 is down (since 2026-01-02T03:00:00Z)", "   3 pods are stuck.", "Open the node: /x", "...and 2 more: /",
		"nodes.\n", "Could not be checked: model servers (timed out).")
}

func TestFindNode(t *testing.T) {
	nodes := []TopologyNode{{Name: "ip-10-0-0-1.eu-west-1.compute.internal"}, {Name: "ip-10-0-0-12.eu-west-1.compute.internal"}, {Name: "gpu-1"}}
	for in, want := range map[string]string{"ip-10-0-0-1": nodes[0].Name, "gpu": "gpu-1", " gpu-1 ": "gpu-1"} {
		if n, err := findNode(nodes, in); err != nil || n.Name != want {
			t.Errorf("findNode(%q) = %v, %v", in, n, err)
		}
	}
	for in, want := range map[string]string{"": "give the name", "ip-10": "several nodes", "nope": "no node"} {
		if _, err := findNode(nodes, in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("findNode(%q): %v", in, err)
		}
	}
}

func TestExplainNodeText(t *testing.T) {
	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	n := TopologyNode{
		Name: "gpu-1", NodePool: "gpu", InstanceType: "g5.xlarge", CapacityType: "spot", CreationTime: "2026-01-01T00:00:00Z", Unschedulable: true,
		GPUCapacity: 1, GPUModel: "A10G", GPUPods: 1, GPUMemTotalMiB: 24 * 1024, GPUMemAllocatedMiB: 12 * 1024,
		CostPerHour: of(0.5), CostSource: string(recommender.PricingSourceSpotMarket), Interruption: &NodeInterruption{Label: ">20%"},
		Taints: []kubernetes.Taint{{Key: "gpu", Effect: "NoSchedule"}},
		Pods:   []TopologyPod{{Namespace: "ml", Name: "llm-0", Requests: TopologyPodResources{CPUCores: 2, MemoryGiB: 8, GPU: 1}, CostPerMonth: of(182.5)}, {Name: "agent", WorkloadType: "daemonset"}},
	}
	wantAll(t, explainNodeText(n, []AttentionItem{{Severity: "warning", Title: "Cannot be removed", Evidence: []string{"A budget blocks it."}}}, "$", now, noLink),
		"NodePool gpu, up for 9 days", "[warning] Cannot be removed. A budget blocks it.", "cordoned", "1 x A10G, used by 1 pod, 12 of 24 GiB",
		"$0.500 an hour, about $365 a month (current Spot market price)", ">20%", "Taints: gpu:NoSchedule", "Pods: 1, plus 1 from DaemonSets", "ml/llm-0: 2.00 cores, 8.0 GiB, 1 GPU, holds about $182.50 a month")
}

func TestSavingsText(t *testing.T) {
	res := savingsResult{asOf: attentionNow, recs: []recommender.NodePoolCapacityRecommendation{
		{NodePoolName: "fine", CurrentCost: 1, Reasoning: "Already the cheapest."},
		{NodePoolName: "web", HasRecommendation: true, CurrentNodes: 4, RecommendedNodes: 3, RecommendedInstanceTypes: []string{"m6g.xlarge"}, CurrentCost: 1, CostSavings: 0.1, CostSavingsPercent: 10,
			Risk: "medium", RiskReasons: []string{"Fewer nodes."}, Reasoning: "Three hold it.", Patch: &recommender.NodePoolPatch{Path: "spec.x", After: "- a\n"}},
	}}
	text, err := savingsText(res, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "Estimated saving: $73 a month, of $1,460", "web: 4 nodes to 3 x m6g.xlarge, $73 less a month (10%), medium risk", "No change proposed: fine")
	text, _ = savingsText(res, "web", "$", noLink)
	wantAll(t, text, "Three hold it.", "Risk: medium. Fewer nodes.", "sized on their requests", "spec.x", "```yaml\n- a\n```", "pool=web")
	text, _ = savingsText(res, "fine", "$", noLink)
	wantAll(t, text, "Already the cheapest.")
	if _, err := savingsText(res, "nope", "$", noLink); err == nil || !strings.Contains(err.Error(), "web, fine") {
		t.Errorf("unknown pool: %v", err)
	}
	text, _ = savingsText(savingsResult{recs: res.recs[:1]}, "", "$", noLink)
	wantAll(t, text, "No NodePool can run on clearly cheaper nodes")
	text, _ = savingsText(savingsResult{recs: []recommender.NodePoolCapacityRecommendation{
		{NodePoolName: "batch", NearlyEmpty: true, CurrentNodes: 1, CurrentCost: 0.1},
		{NodePoolName: "odd", NearlyEmpty: true, CurrentNodes: 2, CurrentCostUnknown: true},
	}}, "", "$", noLink)
	wantAll(t, text, "no cheaper type would help: batch (1 node, $73 a month), odd (2 nodes). What")
}

func TestCanItFitText(t *testing.T) {
	res := fitResult{nodes: []nodeFit{{node: "a", arch: "arm64", copies: 1}, {node: "b", copies: 1, uncertain: 2, tolerations: []string{"gpu"}}}, tooSmall: map[string]int{"CPU": 2}, skipped: 1, unknown: 1}
	for replicas, want := range map[int]string{0: "Yes. There is room for 1 pod", 2: "Yes, if the pods tolerate", 4: "Maybe. There is sure room for 2 of 4", 5: "No. There is room for 2 of 5"} {
		wantAll(t, canItFitText(canItFitArgs{CPU: 1, Replicas: replicas}, res, true, noLink), want, "a, arm64: 1", "b: 1, maybe 2 more, must tolerate gpu", "Not enough free CPU: 2 nodes", "down, cordoned or being removed: 1 node", "could not be read: 1 node", "Karpenter may start")
	}
	for _, in := range []canItFitArgs{{}, {CPU: -1}, {GPUs: 1, GPUMemoryGiB: 2}} {
		if in.check() == nil {
			t.Errorf("%+v was accepted", in)
		}
	}
}

func TestWhatChangedText(t *testing.T) {
	at := attentionNow
	events := []placementhistory.Event{
		{At: at, Type: "node-added", Node: "n1", InstanceType: "m6i.large", CapacityType: "spot", NodePool: "web"},
		{At: at.Add(time.Minute), Type: "pod-moved", Pod: "shop/db-0", From: "n0", To: "n1"},
		{At: at.Add(2 * time.Minute), Type: "node-removed", Node: "n0", Pods: 4, Reason: "Underutilized"},
	}
	text := whatChangedText(events, at.Add(-24*time.Hour), at.Add(-time.Hour), noLink)
	wantAll(t, text, "The history only goes back to", "1 node added, 1 node removed, 1 pod move ", "n0 removed with 4 pods, Underutilized", "n1 added (m6i.large, spot, web)", "shop/db-0 (1)")
	if strings.Index(text, "n0 removed") > strings.Index(text, "n1 added") {
		t.Error("the newest change is not first")
	}
	wantAll(t, whatChangedText(nil, at, time.Time{}, noLink), "Nothing recorded yet")
}

func TestInferenceText(t *testing.T) {
	pods := []llmhealth.PodHealth{
		{Namespace: "llm", Name: "big-0", Model: "Example-70B", Online: true, Running: 3, Waiting: 1, KVCachePercent: of(80.0), TTFTP95Seconds: of(1.5), PreemptionsRecent: of(int64(2))},
		{Namespace: "llm", Name: "small-0", Error: "connection refused"},
	}
	text, err := inferenceText(pods, &litellm.GatewayHealth{Online: true, Pods: 2, InFlightRequests: 4, Recent: &litellm.RecentTraffic{Minutes: 60, TotalRequests: 800, FailedRequests: 10, ErrorRatePct: of(1.25), E2EP95Seconds: of(8.24), OverheadP95Seconds: of(0.031), E2ERequests: 790, OverheadRequests: 12}}, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "2 LLM servers, 1 not answering", "3 running, 1 waiting, KV cache 80% full, first token in 1.50 s (p95), 2 preemptions", "llm/small-0: does not answer. connection refused",
		"Gateway: up, 2 replicas, 4 requests in flight, 0 queued, 1.2% of 800 requests failed in the last hour; 95% of the 790 that were timed took up to 8.2 s, the gateway's own part up to 0.03 s in the 12 where it was timed (estimated from buckets).")
	text, _ = inferenceText(pods, &litellm.GatewayHealth{Error: "timeout"}, "example", "$", noLink)
	wantAll(t, text, "1 LLM server, 0 not answering", "Gateway: does not answer. timeout")
	if strings.Contains(text, "small-0") {
		t.Error("the model filter let another server through")
	}
	text, _ = inferenceText([]llmhealth.PodHealth{
		{Namespace: "llm", Name: "loading", StartingSince: "2026-01-02T03:00:00Z"}, {Namespace: "llm", Name: "away", KubernetesReady: true},
	}, &litellm.GatewayHealth{Error: "timeout", KubernetesReady: true}, "", "$", noLink)
	wantAll(t, text, "2 LLM servers, 2 not answering, 1 of them still starting.", "llm/loading: still starting, since 2026-01-02T03:00:00Z", "llm/away: this app cannot reach it", "Gateway: this app cannot reach it")
	if _, err := inferenceText(pods, nil, "nope", "$", noLink); err == nil {
		t.Error("an unknown model must be an error")
	}
}
