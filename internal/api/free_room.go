package api

import (
	"maps"
	"slices"
	"strings"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// daemonSet is the WorkloadType of pods that are on a node because it is there.
const daemonSet = "daemonset"

// poolKey is how the history names a NodePool or, for nodes without one, the
// node group of the provider: "general", "group/general" or "".
func poolKey(nodePool, nodeGroup string) string {
	if nodePool == "" && nodeGroup != "" {
		return groupPrefix + nodeGroup
	}
	return nodePool
}

const groupPrefix = "group/"

// poolName is a poolKey for people, and none for nodes without a pool.
func poolName(key, none string) string {
	if group, ok := strings.CutPrefix(key, groupPrefix); ok {
		return "node group " + group
	}
	return orText(key, none)
}

// isGroupRoom is the free room of nodes without a NodePool.
func isGroupRoom(kind, name string) bool {
	return kind == costhistory.Free && (name == "" || strings.HasPrefix(name, groupPrefix))
}

// splitFree tells the free room of the node groups apart, which the history has
// in one row for all nodes without a NodePool. What a day does not say the
// group of stays in that row. How many nodes each group had is not recorded, so
// Units is 0 unless there is only one.
func splitFree(rows []costhistory.Row) []costhistory.Row {
	groups := map[string][]costhistory.Row{} // by day
	for _, r := range rows {
		if r.Kind == costhistory.Room && strings.HasPrefix(r.Name, groupPrefix) {
			groups[r.Day] = append(groups[r.Day], r)
		}
	}
	if len(groups) == 0 {
		return rows
	}
	out := make([]costhistory.Row, 0, len(rows))
	for _, r := range rows {
		if r.Kind != costhistory.Free || r.Name != "" || r.Cost <= 0 || len(groups[r.Day]) == 0 {
			out = append(out, r)
			continue
		}
		sum := 0.0
		for _, g := range groups[r.Day] {
			sum += g.Units
		}
		scale := 1.0 // never more than the row it comes from
		if sum > r.Cost {
			scale = r.Cost / sum
		}
		rest := r.Cost - sum*scale
		if rest < r.Cost/1e6 {
			rest = 0
		}
		for _, g := range groups[r.Day] {
			if g.Units <= 0 {
				continue
			}
			part := costhistory.Row{Day: r.Day, Kind: costhistory.Free, Name: g.Name, Cost: g.Units * scale}
			if len(groups[r.Day]) == 1 && rest == 0 {
				part.Units = r.Units
			}
			out = append(out, part)
		}
		if rest > 0 {
			r.Cost, r.Units = rest, 0
			out = append(out, r)
		}
	}
	return out
}

// poolRows is the free room of each pool and what each workload held there, so
// that shareFree can share it inside the pool.
func poolRows(r *CostReport, day string, hours float64) []costhistory.Row {
	over := hours / hoursPerMonth
	room := map[string]float64{"": 0} // always there, to know that the day has it
	for _, p := range r.FreeRoom {
		room[poolKey(p.NodePool, p.NodeGroup)] += p.CostPerMonth * over
	}
	var rows []costhistory.Row
	for _, pool := range slices.Sorted(maps.Keys(room)) {
		rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Room, Name: pool, Units: room[pool]})
	}
	for _, ns := range r.Namespaces {
		for _, w := range ns.Workloads {
			for _, pool := range slices.Sorted(maps.Keys(w.heldIn)) {
				if held := w.heldIn[pool] * over; held > 0 && w.Type != daemonSet {
					rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Held, Namespace: ns.Name, Name: w.Name + "/" + pool, Units: held})
				}
			}
		}
	}
	return rows
}

// sharedRoom is a row of shareFree, never of the history: Units is how much of
// the free room is in the cost of a workload that day.
const sharedRoom = "shared"

// shareFree puts the free room of each day into the costs of the workloads of
// that day, so that namespaces add up to what the cluster cost. The room of a
// pool goes to the workloads that were on it, in proportion to what each held
// there; not to its DaemonSets, which are there because the nodes are. What no
// workload of its pool can take, and the days that do not say the pools, is
// shared over the whole cluster. A day without workloads keeps its free room.
func shareFree(rows []costhistory.Row) []costhistory.Row {
	type inPool struct{ day, pool string }
	type holder struct {
		inPool
		workload costhistory.Row
		held     float64
	}
	key := func(day, namespace, name string) costhistory.Row {
		return costhistory.Row{Day: day, Namespace: namespace, Name: name}
	}
	free, held := map[string]float64{}, map[string]float64{} // by day
	room, heldIn := map[inPool]float64{}, map[inPool]float64{}
	volumes, part := map[costhistory.Row]float64{}, map[costhistory.Row]float64{}
	workloads := map[costhistory.Row]bool{}
	var holders []holder
	for _, r := range rows {
		switch r.Kind {
		case costhistory.Storage:
			volumes[key(r.Day, r.Namespace, r.Name)] += r.Units
		case costhistory.Free:
			free[r.Day] += r.Cost
		case costhistory.Workload:
			workloads[key(r.Day, r.Namespace, r.Name)] = true
		case costhistory.Room:
			room[inPool{r.Day, r.Name}] += r.Units
		}
	}
	onNodes := func(r costhistory.Row) float64 {
		return max(r.Cost-volumes[key(r.Day, r.Namespace, r.Name)], 0)
	}
	for _, r := range rows {
		switch r.Kind {
		case costhistory.Workload:
			held[r.Day] += onNodes(r)
		case costhistory.Held:
			name, pool, _ := strings.Cut(r.Name, "/")
			if k := key(r.Day, r.Namespace, name); workloads[k] {
				in := inPool{r.Day, pool}
				heldIn[in] += r.Units
				holders = append(holders, holder{in, k, r.Units})
			}
		}
	}
	rest := maps.Clone(free)
	for in, cost := range room {
		if heldIn[in] > 0 {
			rest[in.day] -= cost
		}
	}
	for _, h := range holders {
		if all := heldIn[h.inPool]; all > 0 {
			part[h.workload] += room[h.inPool] * h.held / all
		}
	}
	out := make([]costhistory.Row, 0, len(rows))
	for _, r := range rows {
		if held[r.Day] > 0 {
			switch r.Kind {
			case costhistory.Free:
				continue
			case costhistory.Workload:
				if p := part[key(r.Day, r.Namespace, r.Name)] + max(rest[r.Day], 0)*onNodes(r)/held[r.Day]; p > 0 {
					r.Cost += p
					out = append(out, costhistory.Row{Day: r.Day, Kind: sharedRoom, Namespace: r.Namespace, Name: r.Name, Units: p})
				}
			}
		}
		out = append(out, r)
	}
	return out
}
