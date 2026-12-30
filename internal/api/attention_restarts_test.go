package api

import (
	"fmt"
	"slices"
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
	seldom := r("controller", "Error", 17, 1, 2*time.Hour)
	seldom.PodSince = attentionNow.Add(-27 * 24 * time.Hour)
	items := restartItems(attentionInput{now: attentionNow, restarts: []kubernetes.ContainerRestart{
		r("web-1", "Completed", 47, 0, 20*time.Minute), looping, killed,
		r("cache-0", "OOMKilled", 3, 137, 100*time.Hour),
		r("recovered", "Error", 40, 2, 100*time.Hour),
		r("once", "Error", 1, 1, time.Hour),
		seldom,
		r("long-ago", "OOMKilled", 1, 137, 30*24*time.Hour),
	}})
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	text := func(i AttentionItem) string { return i.Title + " | " + strings.Join(i.Evidence, " ") + " | " + i.Path }
	for i, want := range []string{
		"2 containers keep restarting | shop/api-1: 2 restarts in 3 days, the last 3 minutes ago, with exit code 1. It is down now, waiting for the next try. " +
			"shop/web-1: 47 restarts in 3 days, the last 20 minutes ago, without an error. | /cluster/topology?node=node-1&pod=shop%2Fapi-1",
		"2 containers ran out of memory | shop/db-0 (app): killed 30 hours ago, with a limit of 512 MiB. " +
			"shop/cache-0: killed 4 days ago, without a limit: the node was full. Use cannot go above the limit, so what they need is not known. Raise the limit in steps until the use settles; if it keeps growing, it is a leak. | /cluster/topology?node=node-1&pod=shop%2Fdb-0",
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

func TestOOMItemIsPerWorkload(t *testing.T) {
	r := func(workload, pod string, ago time.Duration) kubernetes.ContainerRestart {
		return kubernetes.ContainerRestart{Namespace: "shop", Workload: workload, Pod: pod, Node: "node-" + pod, Container: "app", Alone: true, Restarts: 1, Reason: "OOMKilled", StoppedAt: attentionNow.Add(-ago), MemoryLimitGiB: 0.125}
	}
	down := r("api", "api-1", 20*time.Hour)
	down.Waiting, down.Alone = true, false
	bigger := r("agent", "agent-d", time.Hour)
	bigger.MemoryLimitGiB = 1
	item := oomItem(attentionNow, []kubernetes.ContainerRestart{r("agent", "agent-a", 50*time.Hour), down, r("agent", "agent-b", 3*time.Hour), bigger, r("web", "web-1", 2*time.Hour)})
	want := []string{
		"shop/api-1 (app): killed 20 hours ago, with a limit of 128 MiB. It is down now, waiting for the next try.",
		"shop/agent: killed in 2 pods, the last 3 hours ago, with a limit of 128 MiB.",
		"shop/agent-d: killed 60 minutes ago, with a limit of 1 GiB.",
		"shop/web-1: killed 2 hours ago, with a limit of 128 MiB.",
	}
	if item.Title != "5 containers ran out of memory" || len(item.Evidence) != 5 || !slices.Equal(item.Evidence[:4], want) || !strings.Contains(item.Path, "api-1") {
		t.Errorf("item = %+v", item)
	}
	if oomItem(attentionNow, nil) != nil {
		t.Error("an item without a container")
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

func TestRestartedTogether(t *testing.T) {
	stop := func(ns, pod, node string, ago time.Duration) kubernetes.ContainerRestart {
		return kubernetes.ContainerRestart{
			Namespace: ns, Pod: pod, Node: node, Container: "app", Alone: true, Restarts: 17, Reason: "Error", ExitCode: 1,
			PodSince: attentionNow.Add(-27 * 24 * time.Hour), StoppedAt: attentionNow.Add(-ago),
		}
	}
	group := []kubernetes.ContainerRestart{
		stop("db", "operator-1", "node-1", 47*time.Minute+88*time.Second), stop("gpu", "operator-2", "node-1", 48*time.Minute),
		stop("edge", "gateway-1", "node-1", 47*time.Minute), stop("edge", "gateway-2", "node-1", 47*time.Minute),
	}
	items := func(list ...kubernetes.ContainerRestart) []AttentionItem {
		return restartItems(attentionInput{now: attentionNow, restarts: list})
	}
	got := items(append(group, stop("shop", "web-1", "node-2", 10*time.Hour))...)
	if len(got) != 1 {
		t.Fatalf("items = %+v", got)
	}
	i := got[0]
	if i.Kind != "restarted-together" || i.Title != "4 containers restarted within 2 minutes, 47 minutes ago" || i.Since != attentionNow.Add(-47*time.Minute-88*time.Second).UTC().Format(time.RFC3339) ||
		i.Evidence[0] != "db/operator-1, gpu/operator-2, edge/gateway-1, edge/gateway-2." || i.Evidence[1] != "All on node node-1." || i.Path != "/cluster/topology?node=node-1&pod=db%2Foperator-1" {
		t.Errorf("item = %+v", i)
	}

	other := append([]kubernetes.ContainerRestart{}, group...)
	other[3].Node = "node-2"
	if got := items(other...); len(got) != 1 || got[0].Evidence[1] != "On 2 nodes." {
		t.Errorf("items = %+v", got)
	}
	for name, list := range map[string][]kubernetes.ContainerRestart{
		"too few":       group[:3],
		"spread out":    {group[0], group[1], group[2], stop("edge", "gateway-2", "node-1", 30*time.Minute)},
		"long ago":      {stop("a", "1", "n", 30*time.Hour), stop("b", "2", "n", 30*time.Hour), stop("c", "3", "n", 30*time.Hour), stop("d", "4", "n", 30*time.Hour)},
		"one namespace": {stop("a", "1", "n", time.Hour), stop("a", "2", "n", time.Hour), stop("a", "3", "n", time.Hour), stop("a", "4", "n", time.Hour)},
	} {
		if got := items(list...); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestRestartsSayWhichProbe(t *testing.T) {
	slow := kubernetes.ContainerRestart{
		Namespace: "shop", Pod: "web-1", Alone: true, Restarts: 58, Reason: "Completed", PodSince: attentionNow.Add(-96 * time.Hour), StoppedAt: attentionNow.Add(-2 * time.Hour),
		Probe: &kubernetes.ProbeFailure{Kind: "Liveness", Times: 1900, First: attentionNow.Add(-96 * time.Hour), Last: attentionNow, Slow: true, TimeoutSeconds: 1},
	}
	// Failed while its database started, and runs well since.
	settled := kubernetes.ContainerRestart{Namespace: "shop", Pod: "api-1", Alone: true, Restarts: 5, ExitCode: 1, PodSince: attentionNow.Add(-245 * time.Minute), StoppedAt: attentionNow.Add(-4 * time.Hour)}
	in := attentionInput{now: attentionNow, restarts: []kubernetes.ContainerRestart{slow, settled}, notReady: []kubernetes.NotReadyPod{
		{Namespace: "shop", Pod: "web-1", Alone: true, Since: attentionNow.Add(-time.Hour)}, // listed above
		{Namespace: "shop", Pod: "new", Alone: true, Since: attentionNow.Add(-5 * time.Minute)},
		{Namespace: "shop", Pod: "worker-1", Container: "app", Node: "node-1", Since: attentionNow.Add(-50 * time.Hour), Probe: &kubernetes.ProbeFailure{Kind: "Readiness", Times: 1, Cause: "it answers 503"}},
	}}
	items := restartItems(in)
	if len(items) != 2 || items[0].Title != "1 container keeps restarting" || len(items[0].Evidence) != 1 {
		t.Fatalf("items = %+v", items)
	}
	if got, want := items[0].Evidence[0], "shop/web-1: 58 restarts in 4 days, the last 2 hours ago. Its liveness probe failed at least 1900 times in 4 days: no answer within 1 second, and Kubernetes restarts it for that. If the app is only slow, give the probe more time (timeoutSeconds) or the app more CPU."; got != want {
		t.Errorf("got %q", got)
	}
	i := items[1]
	if i.Kind != "not-ready" || i.Title != "1 pod runs but is not ready" || i.Since == "" || len(i.Evidence) != 1 ||
		i.Evidence[0] != "shop/worker-1 (app): not ready for 2 days, so its Services send it nothing. Its readiness probe failed 1 time: it answers 503." {
		t.Errorf("item = %+v", i)
	}

	in.restarts, in.notReady = nil, nil
	for range maxNames + 2 {
		in.notReady = append(in.notReady, kubernetes.NotReadyPod{Namespace: "shop", Pod: "p", Alone: true, Since: attentionNow.Add(-time.Hour)})
	}
	if items := restartItems(in); len(items) != 1 || items[0].Title != fmt.Sprintf("%d pods run but are not ready", maxNames+2) || items[0].Evidence[maxNames] != "And 2 more." {
		t.Errorf("items = %+v", items)
	}
}

func TestProbeText(t *testing.T) {
	if got := probeText(&kubernetes.ProbeFailure{Kind: "Liveness"}); got != "Its liveness probe failed" {
		t.Errorf("without a count: %q", got)
	}
	if got := probeText(&kubernetes.ProbeFailure{Kind: "Startup", Times: 1, Slow: true}); got != "Its startup probe failed 1 time: no answer in time" {
		t.Errorf("got %q", got)
	}
}
