package kubernetes

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestReadinessOf(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	start := now.Add(-10 * time.Minute)
	make := func(change func(*corev1.Pod)) *corev1.Pod {
		at := metav1.NewTime(start)
		p := &corev1.Pod{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: "vllm", ReadinessProbe: &corev1.Probe{}}, {Image: "sidecar"}}},
			Status: corev1.PodStatus{
				StartTime:         &at,
				Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: at}},
				ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
			},
		}
		change(p)
		return p
	}
	for name, c := range map[string]struct {
		change func(*corev1.Pod)
		want   Readiness
	}{
		"loading": {func(*corev1.Pod) {}, Readiness{StartingSince: start}},
		"ready":   {func(p *corev1.Pod) { p.Status.Conditions[0].Status = corev1.ConditionTrue }, Readiness{Ready: true}},
		"ready, no probe": {func(p *corev1.Pod) {
			p.Status.Conditions[0].Status = corev1.ConditionTrue
			p.Spec.Containers[0].ReadinessProbe = nil
		}, Readiness{}},
		"was ready before": {func(p *corev1.Pod) { p.Status.Conditions[0].LastTransitionTime = metav1.NewTime(now.Add(-time.Minute)) }, Readiness{}},
		"restarted":        {func(p *corev1.Pod) { p.Status.ContainerStatuses[0].RestartCount = 1 }, Readiness{}},
		"takes too long": {func(p *corev1.Pod) {
			at := metav1.NewTime(now.Add(-2 * time.Hour))
			p.Status.StartTime, p.Status.Conditions[0].LastTransitionTime = &at, at
		}, Readiness{}},
		"no status yet": {func(p *corev1.Pod) { p.Status.Conditions = nil }, Readiness{}},
	} {
		if got := readinessOf(make(c.change), "vllm", now); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
