package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

// A node whose removal is blocked runs, and costs, for as long as it is
// blocked: every page has to show it, and none may offer its free room.
func TestANodeBeingRemovedIsCountedButOffersNoRoom(t *testing.T) {
	s := mcpTestServer(t)
	s.karpenterDetected = false
	quantity := corev1.ResourceList{"cpu": resource.MustParse("4"), "memory": resource.MustParse("16Gi")}
	since := metav1.NewTime(time.Now().Add(-30 * 24 * time.Hour).Truncate(time.Second))
	node := func(name string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"node.kubernetes.io/instance-type": "m6i.xlarge"}},
			Status:     corev1.NodeStatus{Capacity: quantity, Allocatable: quantity, Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
		}
	}
	leaving := node("node-old")
	leaving.DeletionTimestamp, leaving.Finalizers = &since, []string{"karpenter.sh/termination"}
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset(node("node-new"), leaving))

	get := func(path string, into any) {
		t.Helper()
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	var summary struct {
		Summary struct {
			TotalNodes int `json:"totalNodes"`
		} `json:"summary"`
	}
	get("/api/v1/cluster/summary", &summary)
	if summary.Summary.TotalNodes != 2 {
		t.Errorf("summary counts %d nodes, want 2", summary.Summary.TotalNodes)
	}
	for _, path := range []string{"/api/v1/nodes", "/api/v1/topology"} {
		var list struct {
			Nodes []struct {
				Name         string `json:"name"`
				LeavingSince string `json:"leavingSince"`
			} `json:"nodes"`
		}
		get(path, &list)
		marked := map[string]string{}
		for _, n := range list.Nodes {
			marked[n.Name] = n.LeavingSince
		}
		if len(marked) != 2 || marked["node-new"] != "" || marked["node-old"] != since.UTC().Format(time.RFC3339) {
			t.Errorf("%s = %v", path, marked)
		}
	}

	session := mcpTestSession(t, s)
	text, _ := ask(t, session, "explain_node", map[string]any{"node": "node-old"})
	wantAll(t, text, "being removed since "+since.UTC().Format(time.RFC3339), "costs money until it is gone")
	text, _ = ask(t, session, "can_it_fit", map[string]any{"cpu": 1})
	wantAll(t, text, "- node-new", "being removed: 1 node")
	if strings.Contains(text, "- node-old") {
		t.Errorf("offers room on a node that is leaving: %s", text)
	}
}

func TestAttentionOnNodesBeingRemoved(t *testing.T) {
	marked := ago(30 * 24 * time.Hour)
	items := buildAttention(attentionInput{
		now: attentionNow,
		nodes: []kubernetes.NodeInfo{
			// Stops answering while it shuts down, and has idle GPUs: both are
			// part of leaving.
			{Name: "old", LeavingSince: marked, GPUCapacity: 1, CreationTime: ago(60 * 24 * time.Hour),
				NotReady: &kubernetes.NodeNotReady{Since: ago(time.Hour), Reason: "NodeStatusUnknown"}},
		},
		disruptions: []kubernetes.NodeDisruptionInfo{
			{NodeName: "old", IsBlocked: true, NodeStillExists: true, FirstSeen: ago(time.Hour), DeletionTime: marked},
		},
	})
	if len(items) != 1 || items[0].ID != "drain-blocked/old" {
		t.Fatalf("items = %v, want only the blocked removal", ids(items))
	}
	if items[0].Since != marked {
		t.Errorf("since %s, want when it was marked (%s), not the oldest event left", items[0].Since, marked)
	}
}
