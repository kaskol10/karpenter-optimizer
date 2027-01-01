package kubernetes

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
)

func TestNodePlaces(t *testing.T) {
	c := &Client{clientset: fake.NewClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{"topology.kubernetes.io/region": "fr-par", "topology.kubernetes.io/zone": "fr-par-2"}},
			Spec:       corev1.NodeSpec{ProviderID: "scaleway://instance/fr-par-2/0000"},
		},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "b"}},
	)}
	places, err := c.NodePlaces(context.Background())
	if err != nil || len(places) != 2 {
		t.Fatalf("places = %v, %v", places, err)
	}
	if want := (config.Place{Cloud: "scaleway", Region: "fr-par", Zone: "fr-par-2"}); places[0] != want || places[1] != (config.Place{}) {
		t.Errorf("places = %+v", places)
	}
}
