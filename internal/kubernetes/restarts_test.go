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
	got, notReady, err := NewClientWithClientset(fake.NewClientset(
		pod("a", corev1.PodRunning, killed, looping),
		pod("fine", corev1.PodRunning, corev1.ContainerStatus{Name: "app"}),
		pod("done", corev1.PodSucceeded, killed),
	)).ListRestarts(context.Background())
	if err != nil || len(got) != 2 || len(notReady) != 0 {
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

func TestListRestartsProbes(t *testing.T) {
	at := func(m int) metav1.Time { return metav1.NewTime(time.Date(2026, 1, 1, 10, m, 0, 0, time.UTC)) }
	pod := func(name string, ready bool, stopped metav1.Time) *corev1.Pod {
		p := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name},
			Spec: corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{
				Name: "app", LivenessProbe: &corev1.Probe{TimeoutSeconds: 1}, ReadinessProbe: &corev1.Probe{TimeoutSeconds: 2},
			}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: ready, RestartCount: 4, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", FinishedAt: stopped}},
			}}},
		}
		if !ready {
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: at(5)}}
		}
		return p
	}
	event := func(name, pod, message string, count int32, first, last metav1.Time) *corev1.Event {
		return &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Reason: "Unhealthy", Message: message, Count: count, FirstTimestamp: first, LastTimestamp: last,
			InvolvedObject: corev1.ObjectReference{Namespace: "shop", Name: pod, FieldPath: "spec.containers{app}"},
		}
	}
	stop := func(name, pod, message string, last metav1.Time) *corev1.Event {
		e := event(name, pod, message, 1, last, last)
		e.Reason = "Killing"
		return e
	}
	slow := `Liveness probe failed: Get "http://192.0.2.1:3000/": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`
	restarts, notReady, err := NewClientWithClientset(fake.NewClientset(
		pod("slow", true, at(30)), pod("late", true, at(10)), pod("waits", false, at(1)),
		pod("quota", true, at(50)), pod("bare", true, at(50)), pod("moved", true, at(50)),
		event("f", "quota", slow, 30, at(0), at(36)), // the last failures were not written down
		stop("g", "quota", "Container app failed liveness probe, will be restarted", at(50)),
		stop("h", "bare", "Container app failed liveness probe, will be restarted", at(49)),
		stop("i", "moved", "Stopping container app", at(50)),
		event("a", "slow", slow, 40, at(0), at(29)),
		event("b", "slow", "Liveness probe failed: HTTP probe failed with statuscode: 503", 2, at(3), at(31)),
		event("c", "late", slow, 9, at(20), at(40)), // began after the last stop
		event("d", "waits", "Readiness probe failed: dial tcp 192.0.2.2:80: connect: connection refused", 7, at(5), at(40)),
		event("e", "waits", "Something else", 7, at(5), at(40)),
	)).ListRestarts(context.Background())
	if err != nil || len(restarts) != 6 || len(notReady) != 1 {
		t.Fatalf("got %+v, %+v, %v", restarts, notReady, err)
	}
	for _, r := range restarts {
		if (r.Pod == "slow" || r.Pod == "quota" || r.Pod == "bare") != (r.Probe != nil) {
			t.Errorf("%s: probe = %+v", r.Pod, r.Probe)
		}
		if r.Pod == "quota" && (r.Probe.Times != 30 || !r.Probe.Slow) || r.Pod == "bare" && (r.Probe.Times != 0 || r.Probe.Kind != "Liveness") {
			t.Errorf("%s = %+v", r.Pod, r.Probe)
		}
		if r.Pod == "slow" && (r.Probe.Kind != "Liveness" || r.Probe.Times != 42 || !r.Probe.Slow || r.Probe.Cause != "" || r.Probe.TimeoutSeconds != 1 || !r.Probe.First.Equal(at(0).Time) || !r.Probe.Last.Equal(at(31).Time)) {
			t.Errorf("slow = %+v", r.Probe)
		}
	}
	w := notReady[0]
	if w.Pod != "waits" || w.Container != "app" || !w.Alone || !w.Since.Equal(at(5).Time) || w.Probe == nil || w.Probe.Times != 7 || w.Probe.Cause != "nothing listens on its port" || w.Probe.TimeoutSeconds != 2 {
		t.Errorf("waits = %+v, %+v", w, w.Probe)
	}
}

func TestProbeCause(t *testing.T) {
	for message, want := range map[string]struct {
		cause string
		slow  bool
	}{
		"failed: HTTP probe failed with statuscode: 503":               {"it answers 503", false},
		`failed: timeout: failed to connect service ":8081" within 5s`: {"", true},
		`errored: command timed out: "check" timed out after 3s`:       {"", true},
		"failed: dial tcp 192.0.2.1:80: connect: connection refused":   {"nothing listens on its port", false},
		"failed: password=example is wrong":                            {"", false},
	} {
		if cause, slow := probeCause(message); cause != want.cause || slow != want.slow {
			t.Errorf("%s: %q, %v", message, cause, slow)
		}
	}
}
