package api

import "sort"

type roomNode struct {
	name        string
	cost        float64
	cpu, memory float64 // free
	pods        [][2]float64
	gone        bool
}

// spareGroup is the nodes among which pods are taken to move.
type spareGroup struct{ pool, group, zone, arch string }

func groupOf(n *TopologyNode) spareGroup {
	return spareGroup{n.NodePool, n.NodeGroup, n.Zone, n.Architecture}
}

func spareable(n *TopologyNode) bool {
	return (n.NodePool != "" || n.NodeGroup != "") && n.GPUCapacity == 0 && !n.PodsUnknown && !n.Unschedulable && n.NotReady == nil && n.LeavingSince == "" && sized(n)
}

// nodesToSpare counts the nodes of the NodePools, and of the node groups of the
// provider, whose pods fit on the other nodes, with each pod's requests changed by changes ("namespace/pod" to
// CPU and memory). Careful on purpose: pods only move within their pool, zone
// and architecture, no pool goes under one node per zone, and nodes with a GPU,
// taking no pods or not healthy are left out. Affinity, spread, disruption
// budgets and the limit of pods per node are not looked at. looked is how many
// nodes were.
func nodesToSpare(nodes []TopologyNode, changes map[string][2]float64) (looked int, spare NodesToSpare) {
	groups := map[spareGroup][]*roomNode{}
	byGroup := map[string]*GroupToSpare{}
	for i := range nodes {
		n := &nodes[i]
		if !spareable(n) {
			continue
		}
		looked++
		room := &roomNode{name: n.Name, cpu: n.CPUUsage.Allocatable, memory: n.MemoryUsage.Allocatable}
		if n.CostPerHour != nil {
			room.cost = *n.CostPerHour * hoursPerMonth
		}
		for _, p := range n.Pods {
			d := changes[p.Namespace+"/"+p.Name]
			ask := [2]float64{max(p.Requests.CPUCores+d[0], 0), max(p.Requests.MemoryGiB+d[1], 0)}
			room.cpu -= ask[0]
			room.memory -= ask[1]
			if p.WorkloadType != "daemonset" { // those go with their node
				room.pods = append(room.pods, ask)
			}
		}
		key := groupOf(n)
		groups[key] = append(groups[key], room)
	}
	for key, group := range groups {
		// The most expensive first, then the one with the least to move.
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].cost != group[j].cost {
				return group[i].cost > group[j].cost
			}
			return len(group[i].pods) < len(group[j].pods)
		})
		for _, n := range group {
			if !moveAway(n, group) {
				continue
			}
			spare.Nodes++
			spare.CostPerMonth += n.cost
			spare.Names = append(spare.Names, n.name)
			if key.pool != "" {
				continue
			}
			g := byGroup[key.group]
			if g == nil {
				g = &GroupToSpare{Name: key.group}
				byGroup[key.group] = g
			}
			g.Nodes++
			g.CostPerMonth += n.cost
			g.Names = append(g.Names, n.name)
		}
	}
	sort.Strings(spare.Names)
	for _, g := range byGroup {
		sort.Strings(g.Names)
		spare.Groups = append(spare.Groups, *g)
	}
	sort.Slice(spare.Groups, func(i, j int) bool { return spare.Groups[i].Name < spare.Groups[j].Name })
	return looked, spare
}

// moveAway puts the pods of n on the other nodes of its group, the largest
// first, each where it leaves the least room. It changes nothing when one does
// not fit.
func moveAway(n *roomNode, group []*roomNode) bool {
	type free struct{ cpu, memory float64 }
	left := map[*roomNode]*free{}
	var others []*roomNode
	for _, o := range group {
		if o != n && !o.gone {
			others = append(others, o)
			left[o] = &free{o.cpu, o.memory}
		}
	}
	if len(others) == 0 {
		return false
	}
	pods := append([][2]float64{}, n.pods...)
	sort.SliceStable(pods, func(i, j int) bool { return pods[i][0]+pods[i][1]/8 > pods[j][0]+pods[j][1]/8 })
	placed := map[*roomNode][][2]float64{}
	for _, p := range pods {
		var best *roomNode
		for _, o := range others {
			f := left[o]
			if f.cpu < p[0] || f.memory < p[1] {
				continue
			}
			if best == nil || f.cpu+f.memory/8 < left[best].cpu+left[best].memory/8 {
				best = o
			}
		}
		if best == nil {
			return false
		}
		left[best].cpu -= p[0]
		left[best].memory -= p[1]
		placed[best] = append(placed[best], p)
	}
	for o, list := range placed {
		o.cpu, o.memory = left[o].cpu, left[o].memory
		o.pods = append(o.pods, list...)
	}
	n.gone = true
	return true
}
