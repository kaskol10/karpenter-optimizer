package api

import (
	"testing"
	"time"
)

func agedNode(name string, now time.Time, age time.Duration, pods ...TopologyPod) TopologyNode {
	n := costNode("general", 100, pods...)
	n.Name, n.CreationTime = name, now.Add(-age).Format(time.RFC3339)
	return n
}

func TestLastingNodes(t *testing.T) {
	now := time.Now()
	old, young := agedNode("old", now, 48*time.Hour), agedNode("young", now, time.Hour)
	unknown := costNode("general", 100)
	unknown.CreationTime = ""
	gpu := agedNode("gpu", now, 48*time.Hour)
	gpu.GPUCapacity = 1
	for name, c := range map[string]struct {
		nodes      []TopologyNode
		want, left int
	}{
		"a new one among older ones": {[]TopologyNode{old, young}, 1, 1},
		"all new":                    {[]TopologyNode{young, young}, 2, 0},
		"new, but for a GPU node":    {[]TopologyNode{young, young, gpu}, 3, 0},
		"start not known":            {[]TopologyNode{unknown, young}, 1, 1},
		"none new":                   {[]TopologyNode{old, old}, 2, 0},
		"no nodes":                   {nil, 0, 0},
	} {
		if got, left := lastingNodes(c.nodes, now); len(got) != c.want || left != c.left {
			t.Errorf("%s: %d nodes, %d left out, want %d and %d", name, len(got), left, c.want, c.left)
		}
	}
}

// A node that came an hour ago is no saving, and its room does not make an older
// one a saving either.
func TestNewNodesAreNoSaving(t *testing.T) {
	now := time.Now()
	full := agedNode("full", now, 72*time.Hour, costPod("shop", "web", 8, 10, nil))
	busy := agedNode("busy", now, 72*time.Hour, costPod("shop", "db", 5, 10, nil))
	burst := agedNode("burst", now, time.Hour, costPod("shop", "peak", 1, 1, nil))
	nodes := []TopologyNode{full, busy, burst}

	if _, spare := nodesToSpare(nodes, nil); spare.Nodes == 0 {
		t.Fatal("the test needs a node that fits when all are counted")
	}
	r := buildRequests(nil, nodes, nil, now)
	if r.SpareNow.Nodes != 0 || r.SpareAfter.Nodes != 0 || r.Nodes != 2 || r.NewNodes != 1 {
		t.Errorf("requests: %+v, %d looked at, %d new", r.SpareNow, r.Nodes, r.NewNodes)
	}
	costs := buildCosts(nodes, nil)
	attachKeeps(costs, nodes)
	if costs.Spare != nil {
		t.Errorf("costs: %+v", costs.Spare)
	}

	nodes[2] = agedNode("burst", now, 25*time.Hour, burst.Pods...)
	if r := buildRequests(nil, nodes, nil, now); r.SpareNow.Nodes != 1 || r.NewNodes != 0 {
		t.Errorf("after a day: %+v, %d new", r.SpareNow, r.NewNodes)
	}
}
