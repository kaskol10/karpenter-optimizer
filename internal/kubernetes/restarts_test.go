package kubernetes

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestListRestarts(t *testing.T) {
	stopped := metav1.NewTime(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	pod := func(name string, phase corev1.PodPhase, statuses ...corev1.ContainerStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name},
			Spec: corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{
				{Name: "app", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")}}}, {Name: "proxy"},
			}},
			Status: corev1.PodStatus{Phase: phase, ContainerStatuses: statuses},
		}
	}
	killed := corev1.ContainerStatus{Name: "app", RestartCount: 3, LastTerminationState: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137, FinishedAt: stopped},
	}}
	looping := corev1.ContainerStatus{Name: "proxy", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	got, err := NewClientWithClientset(fake.NewClientset(
		pod("a", corev1.PodRunning, killed, looping),
		pod("fine", corev1.PodRunning, corev1.ContainerStatus{Name: "app"}),
		pod("done", corev1.PodSucceeded, killed),
	)).ListRestarts(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	a := got[0]
	if a.Pod != "a" || a.Container != "app" || a.Alone || a.Restarts != 3 || a.Reason != "OOMKilled" || a.ExitCode != 137 || !a.StoppedAt.Equal(stopped.Time) || a.MemoryLimitGiB != 0.5 || a.Waiting {
		t.Errorf("killed = %+v", a)
	}
	if p := got[1]; p.Container != "proxy" || !p.Waiting || !p.StoppedAt.IsZero() || p.MemoryLimitGiB != 0 {
		t.Errorf("looping = %+v", p)
	}
}
