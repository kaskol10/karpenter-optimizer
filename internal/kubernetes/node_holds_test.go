package kubernetes

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestParseHold(t *testing.T) {
	for _, c := range []struct {
		reason, message, kind string
		objects               []string
	}{
		{"DisruptionBlocked", "Pdb prevents pod evictions (PodDisruptionBudget=[shop/db])", HoldBudget, []string{"shop/db"}},
		{"DisruptionBlocked", "Pdb prevents pod evictions (PodDisruptionBudget=[shop/db shop/cache])", HoldBudget, []string{"shop/db", "shop/cache"}},
		{"DisruptionBlocked", `Cannot disrupt Node: pdb "shop/db" prevents pod evictions`, HoldBudget, []string{""}},
		{"DisruptionBlocked", `Pod has "karpenter.sh/do-not-disrupt" annotation (Pod=ops/job-1)`, HoldAnnotation, []string{"ops/job-1"}},
		{"DisruptionBlocked", `Disruption is blocked through the "karpenter.sh/do-not-disrupt" annotation`, HoldAnnotation, []string{""}},
		{"DisruptionBlocked", "Node is deleting or marked for deletion", "", nil},
		{"DisruptionBlocked", "Node is nominated for a pending pod", "", nil},
		{"DisruptionBlocked", "Something new", HoldBlocked, []string{""}},
		{"Unconsolidatable", "SpotToSpotConsolidation is disabled, can't replace a spot node with a spot node", HoldSpotOff, []string{""}},
		{"Unconsolidatable", "SpotToSpotConsolidation requires 15 cheaper instance type options than the current candidate to consolidate, got 3", HoldSpotChoice, []string{""}},
		{"Unconsolidatable", `NodePool "web" has consolidation disabled`, HoldPolicy, []string{""}},
		{"Unconsolidatable", "Can't replace with a cheaper node", HoldFits, []string{""}},
		{"Unconsolidatable", "Can't remove without creating 2 candidates", HoldFits, []string{""}},
		{"Unconsolidatable", "Something new", HoldOther, []string{""}},
	} {
		kind, objects := parseHold(c.reason, c.message)
		if kind != c.kind || len(objects) != len(c.objects) {
			t.Errorf("%q: got %q %v", c.message, kind, objects)
			continue
		}
		for i := range objects {
			if objects[i] != c.objects[i] {
				t.Errorf("%q: got %v, want %v", c.message, objects, c.objects)
			}
		}
	}
}

func TestNodeHolds(t *testing.T) {
	now := time.Now()
	n := 0
	ev := func(kind, node, component, reason, message string, ago time.Duration) *corev1.Event {
		n++
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Namespace: "default", Name: "e" + string(rune('a'+n))},
			InvolvedObject: corev1.ObjectReference{Kind: kind, Name: node},
			Source:         corev1.EventSource{Component: component}, Reason: reason, Message: message,
			LastTimestamp: metav1.NewTime(now.Add(-ago)),
		}
	}
	pdb := func(name string, covers, allowed int32) *policyv1.PodDisruptionBudget {
		return &policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name},
			Status:     policyv1.PodDisruptionBudgetStatus{ExpectedPods: covers, DisruptionsAllowed: allowed},
		}
	}
	db := pdb("db", 1, 0)
	yes := true
	db.OwnerReferences = []metav1.OwnerReference{{APIVersion: "postgresql.cnpg.io/v1", Kind: "Cluster", Name: "orders", Controller: &yes}}
	budget := func(name string) string {
		return "Pdb prevents pod evictions (PodDisruptionBudget=[shop/" + name + "])"
	}
	db.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "db-1", Labels: map[string]string{"app": "db"}}, Spec: corev1.PodSpec{NodeName: "n1"}}
	clientset := fake.NewClientset(
		db, pod, pdb("web", 3, 1),
		ev("Node", "n1", "karpenter", "DisruptionBlocked", budget("web"), 5*time.Minute),
		ev("Node", "n6", "karpenter", "DisruptionBlocked", budget("db"), 5*time.Minute), // its pod is on n1 by now
		ev("NodeClaim", "claim-1", "karpenter", "DisruptionBlocked", budget("db"), 5*time.Minute),
		ev("Node", "n2", "karpenter", "Unconsolidatable", "Can't replace with a cheaper node", time.Minute),
		ev("Node", "n3", "karpenter", "Unconsolidatable", "Can't replace with a cheaper node", 5*time.Hour),
		ev("Node", "n4", "someone-else", "DisruptionBlocked", "Something", time.Minute),
		ev("Node", "n5", "karpenter", "DisruptionBlocked", "Node is nominated for a pending pod", time.Minute),
	)
	c := NewClientWithClientset(clientset)
	got, complete, err := c.NodeHolds(context.Background())
	if err != nil || !complete {
		t.Fatal(complete, err)
	}
	if len(got) != 2 || len(got["n1"]) != 1 || len(got["n2"]) != 1 {
		t.Fatalf("got %+v", got)
	}
	h := got["n1"][0]
	if h.Object != "shop/db" || h.Covers == nil || *h.Covers != 1 {
		t.Errorf("n1 = %+v", h)
	}
	if h.Maker == nil || h.Maker.Name != "orders" || !h.Maker.CloudNativePG() || budgetMaker(pdb("web", 3, 1)).CloudNativePG() {
		t.Errorf("made by %+v", h.Maker)
	}
	if got["n2"][0].Kind != HoldFits {
		t.Errorf("n2 = %+v", got["n2"][0])
	}

	// Without the budgets, what the events name is all there is.
	clientset.PrependReactor("list", "poddisruptionbudgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	got, complete, err = c.NodeHolds(context.Background())
	if err != nil || complete || len(got["n1"]) != 1 || got["n1"][0].Object != "shop/web" || len(got["n6"]) != 1 {
		t.Errorf("without budgets: %+v, %v, %v", got, complete, err)
	}
}
