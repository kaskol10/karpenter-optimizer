package kubernetes

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Container is one container of a pod with what it asks for; zero is not set.
type Container struct {
	Name             string
	CPURequest       float64 // cores
	MemoryRequestGiB float64
	CPULimit         float64
	MemoryLimitGiB   float64
	// OOMKilled is true when the last time it stopped it was for lack of memory.
	OOMKilled bool
}

// PodContainers is a running pod with the containers that run all its life.
type PodContainers struct {
	Namespace    string
	Pod          string
	Node         string
	WorkloadName string
	WorkloadType string
	CreatedAt    time.Time
	Containers   []Container
}

// ListPodContainers lists the running pods with what each container requests.
// Init containers are left out unless they keep running beside the others.
func (c *Client) ListPodContainers(ctx context.Context) ([]PodContainers, error) {
	var out []PodContainers
	if err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().Pods("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			if pod := &l.Items[i]; pod.Status.Phase == corev1.PodRunning && pod.Spec.NodeName != "" {
				out = append(out, podContainers(pod))
			}
		}
		return l.Continue, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}
	return out, nil
}

func podContainers(pod *corev1.Pod) PodContainers {
	p := PodContainers{Namespace: pod.Namespace, Pod: pod.Name, Node: pod.Spec.NodeName, WorkloadName: pod.Name, CreatedAt: pod.CreationTimestamp.Time}
	if info, _ := buildPodInfoFromObject(pod); info != nil {
		p.WorkloadName, p.WorkloadType = info.WorkloadName, info.WorkloadType
	}
	killed := map[string]bool{}
	for _, list := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
		for _, s := range list {
			if t := s.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
				killed[s.Name] = true
			}
		}
	}
	specs := append([]corev1.Container{}, pod.Spec.Containers...)
	for _, s := range pod.Spec.InitContainers {
		if s.RestartPolicy != nil && *s.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			specs = append(specs, s)
		}
	}
	for _, s := range specs {
		p.Containers = append(p.Containers, Container{
			Name:             s.Name,
			CPURequest:       s.Resources.Requests.Cpu().AsApproximateFloat64(),
			MemoryRequestGiB: gib(*s.Resources.Requests.Memory()),
			CPULimit:         s.Resources.Limits.Cpu().AsApproximateFloat64(),
			MemoryLimitGiB:   gib(*s.Resources.Limits.Memory()),
			OOMKilled:        killed[s.Name],
		})
	}
	return p
}
