package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestRestartItems(t *testing.T) {
	r := func(pod, reason string, restarts, exit int, ago time.Duration) kubernetes.ContainerRestart {
		return kubernetes.ContainerRestart{
			Namespace: "shop", Pod: pod, Node: "node-1", Container: "app", Alone: true, Restarts: restarts, Reason: reason, ExitCode: exit,
			PodSince: attentionNow.Add(-72 * time.Hour), StoppedAt: attentionNow.Add(-ago),
		}
	}
	looping := r("api-1", "Error", 2, 1, 3*time.Minute)
	looping.Waiting = true
	killed := r("db-0", "OOMKilled", 1, 137, 30*time.Hour)
	killed.MemoryLimitGiB, killed.Alone = 0.5, false
	items := restartItems(attentionInput{now: attentionNow, restarts: []kubernetes.ContainerRestart{
		r("web-1", "Completed", 47, 0, 20*time.Minute), looping, killed,
		r("cache-0", "OOMKilled", 3, 137, 100*time.Hour),
		r("recovered", "Error", 40, 2, 100*time.Hour),
		r("once", "Error", 1, 1, time.Hour),
		r("long-ago", "OOMKilled", 1, 137, 30*24*time.Hour),
	}})
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	text := func(i AttentionItem) string { return i.Title + " | " + strings.Join(i.Evidence, " ") + " | " + i.Path }
	for i, want := range []string{
		"2 containers keep restarting | shop/api-1: 2 restarts in 3 days, the last 3 minutes ago, with exit code 1. It is down now, waiting for the next try. " +
			"shop/web-1: 47 restarts in 3 days, the last 20 minutes ago, without an error. | /cluster/topology?node=node-1&pod=shop%2Fapi-1",
		"2 containers ran out of memory | shop/cache-0: killed 4 days ago, without a limit: its node was full. " +
			"shop/db-0 (app): killed 30 hours ago, with a limit of 512 MiB. | /cluster/topology?node=node-1&pod=shop%2Fcache-0",
	} {
		if got := text(items[i]); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

func TestRestartItemsNameOnlyAFew(t *testing.T) {
	var list []kubernetes.ContainerRestart
	for i := 0; i < maxNames+3; i++ {
		list = append(list, kubernetes.ContainerRestart{Namespace: "shop", Pod: "p", Waiting: true})
	}
	items := restartItems(attentionInput{now: attentionNow, restarts: list})
	if len(items) != 1 || len(items[0].Evidence) != maxNames+1 || items[0].Evidence[maxNames] != "And 3 more." {
		t.Errorf("items = %+v", items)
	}
	if items := restartItems(attentionInput{now: attentionNow}); items != nil {
		t.Errorf("items = %+v", items)
	}
}

func TestSpanAndMemoryText(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "1 minute", 45 * time.Minute: "45 minutes", 26 * time.Hour: "26 hours", 75 * time.Hour: "3 days"} {
		if got := spanText(d); got != want {
			t.Errorf("%v: got %q, want %q", d, got, want)
		}
	}
	if a, b := memoryText(0.5), memoryText(1.5); a != "512 MiB" || b != "1.5 GiB" {
		t.Errorf("got %q, %q", a, b)
	}
}
