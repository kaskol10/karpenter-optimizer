package api

import (
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestTightFits(t *testing.T) {
	t.Parallel()
	pod := func(name, kind string, cpu, memory float64) TopologyPod {
		p := TopologyPod{Namespace: "shop", Name: name + "-1", WorkloadName: name, WorkloadType: kind}
		p.Requests.CPUCores, p.Requests.MemoryGiB = cpu, memory
		return p
	}
	node := func(name string, cost float64, pods ...TopologyPod) TopologyNode {
		n := TopologyNode{Pods: pods, CostPerHour: &cost}
		n.Name, n.NodePool, n.Zone, n.Architecture = name, "general", "a", "arm64"
		n.CPUUsage, n.MemoryUsage = &kubernetes.NodeUsage{Allocatable: 4}, &kubernetes.NodeUsage{Allocatable: 16}
		return n
	}
	nodes := []TopologyNode{
		node("big.region.internal", 2, pod("db", "statefulset", 1, 2), pod("web", "deployment", 0.9, 1), pod("agent", "daemonset", 0.5, 1)),
		node("small", 1, pod("cache", "deployment", 1.5, 2), pod("agent", "daemonset", 0.5, 1), pod("poll", "job", 0.2, 0.1)),
		{},
	}
	jobs := withoutJobs(nodes)
	changes := map[string][2]float64{"shop/db-1": {-0.9, 0}, "shop/cache-1": {-0.2, -1}, "shop/web-1": {0.3, 0}, "shop/agent-1": {-0.4, 0}, "shop/poll-1": noRequest}
	_, spare := nodesToSpare(nodes, jobs)
	got := tightFits(nodes, spare.Names, jobs, changes)
	if len(got) != 1 {
		t.Fatalf("tight = %+v, spare %+v", got, spare)
	}
	f := got[0]
	if f.Resource != "cpu" || !near(f.Need, 1.9) || !near(f.Free, 2) || !f.JobsInTheWay {
		t.Errorf("tight = %+v", f)
	}
	if len(f.Lower) != 3 || f.Lower[0].Name != "db" || !near(f.Lower[0].Less, 0.9) || f.Lower[1].Name != "agent" || f.Lower[2].Name != "cache" {
		t.Errorf("what gives room: %+v", f.Lower)
	}
	want := "They only just fit, so make room first: the pods of big.region.internal request 1900m of CPU, and the other nodes of its zone have 2000m free, less while jobs run."
	if text := f.text(true); text != want+" These request far more CPU than they use: shop/db (900m less), shop/agent (400m less), shop/cache (200m less)." {
		t.Errorf("text = %q", text)
	}
	if text := f.text(false); text != want {
		t.Errorf("before the use is known: %q", text)
	}
	memory := TightFit{Node: "a", Resource: "memory", Need: 1, Free: 1.5}
	if text := memory.text(true); !strings.Contains(text, "1024Mi of memory") || !strings.Contains(text, "1536Mi free.") {
		t.Errorf("memory: %q", text)
	}

	held := []HeldNode{{Name: "big.region.internal", NodePool: "general", Why: kubernetes.HoldSpotOff}}
	spare.Tight = got
	if x := spareSaving(spare, held, true); !x.UpTo || !strings.HasPrefix(x.How, want) || !strings.HasSuffix(x.How, "remove the node.") {
		t.Errorf("saving: %+v", x)
	}
	if x := spareSaving(spare, nil, true); strings.Contains(x.How, "only just fit") {
		t.Errorf("Karpenter did not look at it: %q", x.How)
	}

	nodes[1].Pods = nodes[1].Pods[1:2] // plenty of room
	if got := tightFits(nodes, []string{"big.region.internal"}, jobs, changes); len(got) != 0 {
		t.Errorf("with room: %+v", got)
	}
	if got := tightFits(nodes, nil, jobs, changes); got != nil {
		t.Errorf("without a spare node: %+v", got)
	}
}
