package kubernetes

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestRestlessHolds(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	every := func(workload string, step, since time.Duration) (out []PodStart) {
		for ago := since; ago >= 0; ago -= step {
			out = append(out, PodStart{At: now.Add(-ago), Workload: workload})
		}
		return out
	}
	busy := append(every("ci/sync", 5*time.Minute, 50*time.Minute), every("ci/poll", time.Minute, 50*time.Minute)...)
	got := RestlessHolds(busy, 5*time.Minute, now)
	if len(got) != 2 || got[0].Kind != HoldRestless || got[0].Object != "ci/poll" || got[1].Object != "ci/sync" {
		t.Fatalf("got %+v", got)
	}
	if want := "62 pods started on it in the last 50 minutes, never more than 1m apart. Karpenter waits for 5m without a change (consolidateAfter)."; got[0].Message != want {
		t.Errorf("message = %q", got[0].Message)
	}
	for name, holds := range map[string][]NodeHold{
		"waits for less than the pause": RestlessHolds(busy, 30*time.Second, now),
		"no wait":                       RestlessHolds(busy, 0, now),
		"no pods":                       RestlessHolds(nil, 5*time.Minute, now),
		"known for too short":           RestlessHolds(every("ci/poll", time.Minute, 20*time.Minute), 5*time.Minute, now),
		"quiet since a while":           RestlessHolds(busy, 5*time.Minute, now.Add(6*time.Minute)),
		"a deployment now":              RestlessHolds([]PodStart{{At: now.Add(-40 * time.Minute)}, {At: now}}, 5*time.Minute, now),
	} {
		if holds != nil {
			t.Errorf("%s: %+v", name, holds)
		}
	}
	var many []PodStart
	for i := range 40 {
		many = append(many, PodStart{At: now.Add(-time.Duration(i) * time.Minute), Workload: fmt.Sprint("ci/", i)})
	}
	if got := RestlessHolds(many, 5*time.Minute, now); len(got) != restlessNames {
		t.Errorf("names %d", len(got))
	}
}

func TestPodStarts(t *testing.T) {
	ev := func(name, reason, message string, ago time.Duration) *corev1.Event {
		return &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Namespace: "ci", Name: name + "." + reason}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "ci", Name: name},
			Reason: reason, Message: message, LastTimestamp: metav1.NewTime(time.Now().Add(-ago)),
		}
	}
	c := NewClientWithClientset(fake.NewClientset(
		ev("poll-29000001-abcde", "Scheduled", "Successfully assigned ci/poll-29000001-abcde to n1", time.Minute),
		ev("web-0", "Scheduled", "Successfully assigned ci/web-0 to n2", time.Minute),
		ev("old-0", "Scheduled", "Successfully assigned ci/old-0 to n2", 3*time.Hour),
		ev("web-0", "Pulled", "Something to n2", time.Minute),
	))
	got, err := c.PodStarts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got["n1"]) != 1 || got["n1"][0].Workload != "ci/poll" || len(got["n2"]) != 1 || got["n2"][0].Workload != "ci/web-0" {
		t.Errorf("got %+v", got)
	}
	if waits, err := c.ConsolidateAfter(context.Background()); err != nil || waits != nil {
		t.Errorf("without NodePools: %v, %v", waits, err)
	}
}

func TestPodStartNamesTheWorkload(t *testing.T) {
	for pod, want := range map[string]string{
		"poll-29000001-abcde":  "ci/poll",
		"ci-runner-x2x4z":      "ci/ci-runner",
		"web-7d9f8b6c4-x2x4z":  "ci/web",
		"db-0":                 "ci/db-0",
		"nightly-build":        "ci/nightly-build",
		"migrate-v2-x2x4z":     "ci/migrate-v2",
		"web-frontend-x2x4z":   "ci/web-frontend",
		"web-7d9f8b6c4-abcde0": "ci/web-7d9f8b6c4-abcde0",
	} {
		_, start, ok := podStart(corev1.Event{Reason: "Scheduled", Message: "Successfully assigned x to n1", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "ci", Name: pod}})
		if !ok || start.Workload != want {
			t.Errorf("%s is of %s, want %s", pod, start.Workload, want)
		}
	}
}

func TestShortDuration(t *testing.T) {
	var got []string
	for _, d := range []time.Duration{30 * time.Second, 5 * time.Minute, 90 * time.Second, time.Hour, 61200 * time.Millisecond} {
		got = append(got, shortDuration(d))
	}
	if s := strings.Join(got, " "); s != "30s 5m 1m30s 1h 1m1s" {
		t.Errorf("got %s", s)
	}
}
