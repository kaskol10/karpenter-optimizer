package kubernetes

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestGoneNodes(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	event := func(node, reason, message string, ago time.Duration) corev1.Event {
		return corev1.Event{InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: node}, Reason: reason, Message: message, LastTimestamp: metav1.NewTime(now.Add(-ago))}
	}
	events := []corev1.Event{
		event("empty", "Ready", "Status condition transitioned, Type: Ready, Status: False -> True", 50*time.Minute),
		event("empty", "DisruptionTerminating", "Disrupting Node: Empty", 31*time.Minute),
		event("empty", "InstanceTerminating", "Instance is terminating", 30*time.Minute),
		event("empty", "Ready", "Status condition transitioned, Type: Ready, Status: True -> False, Message: node is shutting down", 29*time.Minute),
		event("taken", "DisruptionTerminating", "Disrupting Node: Underutilized/Delete", 9*time.Minute),
		event("taken", "SpotInterrupted", "Spot interruption warning was triggered", 10*time.Minute),
		event("by-hand", "RemovingNode", "Node by-hand event: Removing Node by-hand from Controller", 20*time.Minute),
		event("there", "DisruptionTerminating", "Disrupting Node: Drifted", time.Minute),
		event("long-ago", "DisruptionTerminating", "Disrupting Node: Empty", 30*time.Hour),
		event("quiet", "DisruptionBlocked", "Node isn't initialized", time.Minute),
	}
	got := goneNodes(events, map[string]bool{"there": true}, now.Add(-24*time.Hour))
	want := []struct{ name, reason string }{{"taken", "SpotInterrupted"}, {"by-hand", ""}, {"empty", "Empty"}}
	if len(got) != len(want) {
		t.Fatalf("gone = %+v", got)
	}
	for i, w := range want {
		if got[i].NodeName != w.name || got[i].Reason != w.reason || got[i].NodeStillExists {
			t.Errorf("gone[%d] = %+v, want %v", i, got[i], w)
		}
	}
	if got[2].LastSeen != now.Add(-30*time.Minute).Format(time.RFC3339) || got[2].EventCount != 2 {
		t.Errorf("empty = %+v", got[2])
	}
}
