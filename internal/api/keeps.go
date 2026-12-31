package api

import (
	"maps"
	"math"
	"slices"
	"sort"
	"time"
)

// keepsMost is how many workloads are tried one by one, those that cost the
// most first: what costs little rarely keeps a node.
const keepsMost = 60

// noRequest is the change that takes a pod away.
var noRequest = [2]float64{math.Inf(-1), math.Inf(-1)}

// withoutJobs is the change that takes the pods of jobs away.
func withoutJobs(nodes []TopologyNode) map[string][2]float64 {
	jobs := map[string][2]float64{}
	for i := range nodes {
		for _, p := range nodes[i].Pods {
			if p.WorkloadType == "job" {
				jobs[p.Namespace+"/"+p.Name] = noRequest
			}
		}
	}
	return jobs
}

// attachKeeps works out which nodes are there for one workload alone, and which
// for the quiet ones together: the nodes whose pods would fit on the others
// without it, on top of those that could go already. Same rules and limits as
// nodesToSpare. A job that runs for a minute can fill the last room there is, and
// the answer would change every other minute, so jobs are left out, and so are nodes
// that started in the last day.
func attachKeeps(r *CostReport, nodes []TopologyNode) {
	nodes, _ = lastingNodes(nodes, time.Now())
	jobs := withoutJobs(nodes)
	looked, now := nodesToSpare(nodes, jobs)
	if looked == 0 {
		return
	}
	r.keepsKnown = true
	if now.Nodes > 0 {
		r.Spare = &now
	}
	pods := map[string][]string{} // workload -> its pods, "namespace/name"
	for i := range nodes {
		for _, p := range nodes[i].Pods {
			if p.WorkloadType == "daemonset" {
				continue // goes with its node
			}
			name := p.WorkloadName
			if name == "" {
				name = p.Name
			}
			pods[p.Namespace+"/"+name] = append(pods[p.Namespace+"/"+name], p.Namespace+"/"+p.Name)
		}
	}
	without := func(workloads ...string) *NodesToSpare {
		gone := maps.Clone(jobs)
		for _, w := range workloads {
			for _, p := range pods[w] {
				gone[p] = noRequest
			}
		}
		_, then := nodesToSpare(nodes, gone)
		if then.Nodes <= now.Nodes || then.CostPerMonth-now.CostPerMonth < minSaving {
			return nil
		}
		more := &NodesToSpare{Nodes: then.Nodes - now.Nodes, CostPerMonth: then.CostPerMonth - now.CostPerMonth}
		names := slices.DeleteFunc(slices.Clone(then.Names), func(n string) bool { return slices.Contains(now.Names, n) })
		if len(names) == more.Nodes { // else other nodes would go than now: no telling which
			more.Names = names
		}
		return more
	}

	type one struct {
		key string
		w   *WorkloadCost
	}
	var all []one
	var quiet []string
	for i := range r.Namespaces {
		ns := &r.Namespaces[i]
		for j := range ns.Workloads {
			w := &ns.Workloads[j]
			key := ns.Name + "/" + w.Name
			if len(pods[key]) == 0 {
				continue
			}
			all = append(all, one{key, w})
			if w.Quiet != nil {
				quiet = append(quiet, key)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].w.NodesPerMonth > all[j].w.NodesPerMonth })
	for _, x := range all[:min(len(all), keepsMost)] {
		x.w.Keeps = without(x.key)
	}
	if len(quiet) > 0 {
		r.quietKeeps = without(quiet...)
	}
}
