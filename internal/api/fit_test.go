package api

import (
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func roomyNode(name string, freeCPU, freeMem float64) TopologyNode {
	return TopologyNode{
		Name:        name,
		CPUUsage:    &kubernetes.NodeUsage{Used: 16 - freeCPU, Allocatable: 16},
		MemoryUsage: &kubernetes.NodeUsage{Used: 64 - freeMem, Allocatable: 64},
	}
}

func TestFitPods(t *testing.T) {
	down, cordoned, unread := roomyNode("down", 16, 64), roomyNode("cordoned", 16, 64), roomyNode("unread", 16, 64)
	down.NotReady = &kubernetes.NodeNotReady{}
	cordoned.Unschedulable = true
	unread.PodsUnknown = true
	tainted := roomyNode("tainted", 16, 64)
	tainted.Taints = []kubernetes.Taint{{Key: "team", Value: "ml", Effect: "NoSchedule"}, {Key: "soft", Effect: "PreferNoSchedule"}}

	got := fitPods([]TopologyNode{
		tainted, down, cordoned, unread,
		roomyNode("small", 2, 64), roomyNode("big", 8, 64), roomyNode("no-memory", 8, 1), roomyNode("full", 1, 1),
	}, fitRequest{CPU: 2, MemoryGiB: 4})

	if len(got.nodes) != 3 || got.nodes[0].node != "big" || got.nodes[0].copies != 4 || got.nodes[1].node != "small" || got.nodes[1].copies != 1 {
		t.Fatalf("nodes = %+v", got.nodes)
	}
	last := got.nodes[2]
	if last.node != "tainted" || last.copies != 8 || len(last.tolerations) != 1 || last.tolerations[0] != "team=ml" {
		t.Errorf("tainted node = %+v", last)
	}
	if got.skipped != 2 || got.unknown != 1 || got.tooSmall["memory"] != 1 || got.tooSmall["CPU and memory"] != 1 {
		t.Errorf("result = %+v", got)
	}
}

func TestGPUCopies(t *testing.T) {
	pod := func(gpu, mem float64, devices ...kubernetes.GPUDevice) TopologyPod {
		return TopologyPod{Requests: TopologyPodResources{GPU: gpu, GPUMemMiB: mem}, GPUDevices: devices}
	}
	node := func(hami bool, pods ...TopologyPod) TopologyNode { // two cards of 80 GiB
		return TopologyNode{GPUCapacity: 2, GPUMemTotalMiB: 160 * 1024, HamiDetected: hami, Pods: pods}
	}
	slice := pod(1, 50*1024, kubernetes.GPUDevice{UUID: "a", MemoryMiB: 50 * 1024})
	for name, c := range map[string]struct {
		node        TopologyNode
		req         fitRequest
		sure, maybe int
	}{
		"no GPUs":                         {TopologyNode{}, fitRequest{GPUs: 1}, 0, 0},
		"whole cards, one taken":          {node(false, pod(1, 0)), fitRequest{GPUs: 1}, 1, 0},
		"two cards wanted, one taken":     {node(false, pod(1, 0)), fitRequest{GPUs: 2}, 0, 0},
		"a shared card is not a free one": {node(true, slice), fitRequest{GPUs: 1}, 1, 0},
		// 30 GiB left on card a, 80 on the other: free memory of two cards
		// does not add up for one pod.
		"slices per card":            {node(true, slice), fitRequest{GPUMemoryGiB: 40}, 2, 0},
		"larger than one card":       {node(true, slice), fitRequest{GPUMemoryGiB: 100}, 0, 0},
		"card of the pod not known":  {node(true, slice, pod(1, 20*1024)), fitRequest{GPUMemoryGiB: 30}, 1, 2},
		"whole card, card not known": {node(true, pod(1, 20*1024)), fitRequest{GPUs: 1}, 1, 1},
		"card memory not known":      {TopologyNode{GPUCapacity: 1}, fitRequest{GPUMemoryGiB: 1}, 0, 0},
	} {
		if sure, maybe := gpuCopies(c.node, c.req); sure != c.sure || maybe != c.maybe {
			t.Errorf("%s: %d sure and %d maybe, want %d and %d", name, sure, maybe, c.sure, c.maybe)
		}
	}
}
