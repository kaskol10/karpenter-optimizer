package kubernetes

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ContainerRestart is a container of a running pod that has stopped and was
// started again. Kubernetes only keeps the last stop, and the count since the
// pod was created.
type ContainerRestart struct {
	Namespace      string
	Pod            string
	Node           string
	Container      string
	Alone          bool // the only container of its pod
	Restarts       int
	PodSince       time.Time
	StoppedAt      time.Time // zero when not known
	Reason         string    // OOMKilled, Error, Completed...
	ExitCode       int
	MemoryLimitGiB float64 // 0 without a limit
	// Waiting is true while Kubernetes holds it back after repeated crashes
	// (CrashLoopBackOff).
	Waiting bool
}

// ListRestarts lists the containers of running pods that were restarted.
func (c *Client) ListRestarts(ctx context.Context) ([]ContainerRestart, error) {
	var out []ContainerRestart
	if err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().Pods("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			if pod := &l.Items[i]; pod.Status.Phase == corev1.PodRunning && pod.DeletionTimestamp == nil {
				out = append(out, podRestarts(pod)...)
			}
		}
		return l.Continue, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}
	return out, nil
}

func podRestarts(pod *corev1.Pod) []ContainerRestart {
	limits := map[string]float64{}
	for _, list := range [][]corev1.Container{pod.Spec.InitContainers, pod.Spec.Containers} {
		for _, s := range list {
			limits[s.Name] = gib(*s.Resources.Limits.Memory())
		}
	}
	var out []ContainerRestart
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, s := range list {
			waiting := s.State.Waiting != nil && s.State.Waiting.Reason == "CrashLoopBackOff"
			if s.RestartCount == 0 && !waiting {
				continue
			}
			r := ContainerRestart{
				Namespace: pod.Namespace, Pod: pod.Name, Node: pod.Spec.NodeName, Container: s.Name, Alone: len(pod.Spec.Containers) == 1,
				Restarts: int(s.RestartCount), PodSince: pod.CreationTimestamp.Time, MemoryLimitGiB: limits[s.Name], Waiting: waiting,
			}
			if t := s.LastTerminationState.Terminated; t != nil {
				r.StoppedAt, r.Reason, r.ExitCode = t.FinishedAt.Time, t.Reason, int(t.ExitCode)
			}
			out = append(out, r)
		}
	}
	return out
}
