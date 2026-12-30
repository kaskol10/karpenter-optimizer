package kubernetes

import (
	"context"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WaitingLLMPod is an LLM server (vLLM, SGLang) whose containers do not run yet.
type WaitingLLMPod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// NoNode is true while no node has taken it, such as when GPU nodes only
	// run in working hours. Otherwise it is being started on its node.
	NoNode bool `json:"noNode"`
}

// WaitingLLMPods lists the LLM servers that FindLLMPods leaves out because
// they do not run yet, by name.
func (c *Client) WaitingLLMPods(ctx context.Context) ([]WaitingLLMPod, error) {
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: "status.phase=Pending"})
	if err != nil {
		return nil, fmt.Errorf("failed to list pending pods: %w", err)
	}
	out := []WaitingLLMPod{}
	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodPending || pod.DeletionTimestamp != nil {
			continue
		}
		if marker, _, _ := detectLLMServing(&pod); marker != "" {
			out = append(out, WaitingLLMPod{Namespace: pod.Namespace, Name: pod.Name, NoNode: pod.Spec.NodeName == ""})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name
	})
	return out, nil
}
