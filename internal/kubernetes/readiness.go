package kubernetes

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

// maxStart is how long a server may take to get ready the first time. Loading
// a large model takes tens of minutes; after this, something else is wrong.
const maxStart = time.Hour

// Readiness is what Kubernetes knows about a server that this app may not
// reach itself.
type Readiness struct {
	// Ready is true when the readiness probe of the server passes. False too
	// when it has no such probe: Kubernetes then calls it ready unasked.
	Ready bool
	// StartingSince is when the pod started, while it has not been ready yet
	// and has not failed either. Zero otherwise.
	StartingSince time.Time
}

// readinessOf reads the container that runs image.
func readinessOf(pod *corev1.Pod, image string, now time.Time) Readiness {
	probed := false
	for _, c := range pod.Spec.Containers {
		if c.Image == image && c.ReadinessProbe != nil {
			probed = true
		}
	}
	var ready *corev1.PodCondition
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == corev1.PodReady {
			ready = &pod.Status.Conditions[i]
		}
	}
	if ready == nil || pod.Status.StartTime == nil {
		return Readiness{}
	}
	if ready.Status == corev1.ConditionTrue {
		return Readiness{Ready: probed}
	}
	start := pod.Status.StartTime.Time
	for _, s := range pod.Status.ContainerStatuses {
		if s.RestartCount > 0 || s.State.Running == nil {
			return Readiness{} // it stopped before: not just slow
		}
	}
	// The condition only changes its time when it changes, so a time after the
	// start means that the pod was ready once.
	if ready.LastTransitionTime.Sub(start) > time.Minute || now.Sub(start) > maxStart {
		return Readiness{}
	}
	return Readiness{StartingSince: start}
}
