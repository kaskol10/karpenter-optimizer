package kubernetes

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/karpenter-optimizer/internal/config"
)

// NodePlaces says where each node runs: the scheme of its provider ID, and its
// region and zone labels.
func (c *Client) NodePlaces(ctx context.Context) ([]config.Place, error) {
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}
	places := make([]config.Place, 0, len(nodes.Items))
	for _, n := range nodes.Items {
		cloud, _, _ := strings.Cut(n.Spec.ProviderID, "://")
		places = append(places, config.Place{
			Cloud:  cloud,
			Region: n.Labels[corev1.LabelTopologyRegion],
			Zone:   n.Labels[corev1.LabelTopologyZone],
		})
	}
	return places, nil
}
