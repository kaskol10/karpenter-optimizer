package kubernetes

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Nodes of EKS managed node groups carry their own capacity type label.
func TestGetAllNodesWithUsageCapacityType(t *testing.T) {
	labels := map[string]map[string]string{
		"karpenter":         {"karpenter.sh/capacity-type": "spot"},
		"managed-spot":      {"eks.amazonaws.com/capacityType": "SPOT"},
		"managed-on-demand": {"eks.amazonaws.com/capacityType": "ON_DEMAND"},
		"unknown":           {},
	}
	want := map[string]string{"karpenter": "spot", "managed-spot": "spot", "managed-on-demand": "on-demand", "unknown": ""}
	clientset := fake.NewSimpleClientset()
	for name, l := range labels {
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: l}}
		if _, err := clientset.CoreV1().Nodes().Create(context.Background(), node, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err := NewClientWithClientset(clientset).GetAllNodesWithUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != len(want) {
		t.Fatalf("got %d nodes, want %d", len(nodes), len(want))
	}
	for _, n := range nodes {
		if n.CapacityType != want[n.Name] {
			t.Errorf("%s = %q, want %q", n.Name, n.CapacityType, want[n.Name])
		}
	}
}
