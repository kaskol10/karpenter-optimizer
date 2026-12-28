package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

func emptyNode(name, pool string, age time.Duration, cores, gib float64) kubernetes.NodeInfo {
	return kubernetes.NodeInfo{
		Name: name, NodePool: pool, InstanceType: "m6i.xlarge", CapacityType: "spot", CreationTime: ago(age),
		CPUUsage: &kubernetes.NodeUsage{Used: cores, Allocatable: 4}, MemoryUsage: &kubernetes.NodeUsage{Used: gib, Allocatable: 16},
	}
}

func TestNearlyEmptyItems(t *testing.T) {
	leaving, down, gpu, unknown := emptyNode("leaving", "ci", 48*time.Hour, 0, 0), emptyNode("down", "ci", 48*time.Hour, 0, 0), emptyNode("gpu", "ci", 48*time.Hour, 0, 0), emptyNode("unknown", "ci", 48*time.Hour, 0, 0)
	leaving.LeavingSince, down.NotReady, gpu.GPUCapacity, unknown.PodsUnknown = ago(time.Hour), &kubernetes.NodeNotReady{}, 1, true
	in := attentionInput{
		now: attentionNow, currency: "$",
		nodes: []kubernetes.NodeInfo{
			emptyNode("ci-1", "ci", 48*time.Hour, 0.2, 0.16), emptyNode("new", "ci", time.Hour, 0, 0), emptyNode("full", "ci", 48*time.Hour, 3, 1),
			emptyNode("memory", "ci", 48*time.Hour, 0.1, 9), emptyNode("no-pool", "", 48*time.Hour, 0, 0), emptyNode("uses-more", "ci", 48*time.Hour, 0, 0), leaving, down, gpu, unknown,
		},
		quietPods: map[string][]kubernetes.PodInfo{
			"ci-1": {
				{Namespace: "ci", Name: "controller-1", WorkloadName: "controller", WorkloadType: "deployment", Phase: "Running", NodeSelector: map[string]string{"team": "ci", "kubernetes.io/os": "linux"}},
				{Namespace: "ops", Name: "agent-1", WorkloadName: "agent", WorkloadType: "daemonset", Phase: "Running", NodeSelector: map[string]string{"agent": "yes"}},
			},
			"uses-more": {{Namespace: "ci", Name: "job", WorkloadName: "job", WorkloadType: "job", Phase: "Running"}},
		},
		podUse: map[string]usage.PodUsage{"ci/job": {CPUCores: 3}, "ci/controller-1": {CPUCores: 0.01}},
		price:  func(string, string) (float64, string, bool) { return 0.1, "", true },
	}
	items := nearlyEmptyItems(in)
	if len(items) != 1 || items[0].Title != "Node ci-1 of NodePool ci is nearly empty" || items[0].CostPerHour != 0.1 || items[0].Path != "/cluster/topology?node=ci-1" {
		t.Fatalf("items = %+v", items)
	}
	text := strings.Join(items[0].Evidence, " ")
	for _, part := range []string{"5% of the CPU and 1% of the memory", "$0.10 an hour, about $73", "it runs: ci/controller.", "ci/controller only runs on nodes with team=ci.", "if jobs come and go"} {
		if !strings.Contains(text, part) {
			t.Errorf("evidence %q misses %q", text, part)
		}
	}
	if strings.Contains(text, "agent") || strings.Contains(text, "linux") {
		t.Errorf("evidence names a DaemonSet or the system: %q", text)
	}

	// Several nodes of a pool are one item; without a price none is claimed.
	in.nodes = append(in.nodes, emptyNode("ci-2", "ci", 48*time.Hour, 0, 0), emptyNode("web-1", "web", 48*time.Hour, 0, 0))
	in.price = nil
	items = nearlyEmptyItems(in)
	if got := ids(items); len(got) != 2 || got[0] != "node-nearly-empty/ci" || got[1] != "node-nearly-empty/web" {
		t.Fatalf("items = %v", got)
	}
	if items[0].Title != "2 nodes of NodePool ci are nearly empty" || items[0].Path != "/cluster/topology?pool=ci" || strings.Contains(strings.Join(items[0].Evidence, " "), "$") {
		t.Errorf("item = %+v", items[0])
	}
	if !strings.Contains(strings.Join(items[1].Evidence, " "), "Only DaemonSets run there now.") {
		t.Errorf("evidence = %q", items[1].Evidence)
	}
}

func TestPinnedText(t *testing.T) {
	got := pinnedText(map[string]map[string]bool{"ci\nteam=ci": {"runner-a": true, "runner-b": true}, "ops\nteam=ci": {"controller": true}})
	if len(got) != 2 || got[0] != "2 workloads of ci only run on nodes with team=ci." || got[1] != "ops/controller only runs on nodes with team=ci." {
		t.Errorf("got %q", got)
	}
}
