package api

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

const (
	// A node is nearly empty when its pods request, and use, less than this
	// part of its CPU and of its memory.
	nearlyEmptyShare = recommender.NearlyEmptyShare
	// nearlyEmptyAge leaves out nodes Karpenter may still fill or remove.
	nearlyEmptyAge = 24 * time.Hour
)

// nearlyEmptyNodes are the Karpenter nodes whose pods, DaemonSets included,
// request little of them, by name. GPU nodes have their own items.
func nearlyEmptyNodes(nodes []kubernetes.NodeInfo, now time.Time) map[string]bool {
	out := map[string]bool{}
	for _, n := range nodes {
		if n.NodePool == "" || n.GPUCapacity > 0 || n.PodsUnknown || n.LeavingSince != "" || n.NotReady != nil {
			continue
		}
		if created, err := time.Parse(time.RFC3339, n.CreationTime); err != nil || now.Sub(created) < nearlyEmptyAge {
			continue
		}
		if smallPart(n.CPUUsage, 0) && smallPart(n.MemoryUsage, 0) {
			out[n.Name] = true
		}
	}
	return out
}

// smallPart is whether what is requested, or used if that is more, is less
// than nearlyEmptyShare of what pods can have.
func smallPart(u *kubernetes.NodeUsage, used float64) bool {
	return u != nil && u.Allocatable > 0 && max(u.Used, used) < u.Allocatable*nearlyEmptyShare
}

// nearlyEmptyItems is one item for each NodePool with nearly empty nodes.
func nearlyEmptyItems(in attentionInput) []AttentionItem {
	type pool struct {
		nodes  []kubernetes.NodeInfo
		cost   float64
		priced bool
	}
	pools := map[string]*pool{}
	quiet := nearlyEmptyNodes(in.nodes, in.now)
	for _, n := range in.nodes {
		if !quiet[n.Name] {
			continue
		}
		cpu, memory := 0.0, 0.0
		for _, p := range in.quietPods[n.Name] {
			u := in.podUse[p.Namespace+"/"+p.Name]
			cpu += u.CPUCores
			memory += u.MemoryGiB
		}
		if !smallPart(n.CPUUsage, cpu) || !smallPart(n.MemoryUsage, memory) {
			continue // requests little and uses more
		}
		p := pools[n.NodePool]
		if p == nil {
			p = &pool{priced: true}
			pools[n.NodePool] = p
		}
		cost, known := 0.0, false
		if in.price != nil && n.InstanceType != "" {
			cost, _, known = in.price(n.InstanceType, pricedCapacityType(n.CapacityType))
		}
		p.nodes, p.cost, p.priced = append(p.nodes, n), p.cost+cost, p.priced && known
	}
	var items []AttentionItem
	for _, name := range sortedKeysOf(pools) {
		p := pools[name]
		item := AttentionItem{
			ID: "node-nearly-empty/" + name, Kind: "node-nearly-empty", Severity: severitySaving, Basis: basisMeasured,
			Action: "See what is on it", Path: pathTo("/cluster/topology", "node", p.nodes[0].Name),
		}
		runs, cost := "Besides DaemonSets it runs: ", "It costs %s%.2f an hour, about %s%s if it runs all month."
		if len(p.nodes) == 1 {
			n := p.nodes[0]
			item.Title = fmt.Sprintf("Node %s of NodePool %s is nearly empty", shortNode(n.Name), name)
			item.Evidence = append(item.Evidence, fmt.Sprintf("Its pods request %s of the CPU and %s of the memory.",
				percent(n.CPUUsage.Used, n.CPUUsage.Allocatable), percent(n.MemoryUsage.Used, n.MemoryUsage.Allocatable)))
		} else {
			item.Title = fmt.Sprintf("%d nodes of NodePool %s are nearly empty", len(p.nodes), name)
			item.Evidence = append(item.Evidence, fmt.Sprintf("On each, pods request less than %.0f%% of the CPU and of the memory.", nearlyEmptyShare*100))
			item.Action, item.Path = "See the nodes", pathTo("/cluster/topology", "pool", name)
			runs, cost = "Besides DaemonSets they run: ", "They cost %s%.2f an hour, about %s%s if they run all month."
		}
		if p.priced {
			item.CostPerHour = p.cost
			item.Evidence = append(item.Evidence, fmt.Sprintf(cost, in.currency, p.cost, in.currency, whole(p.cost*hoursPerMonth)))
		}
		workloads, pinned := map[string]string{}, map[string]map[string]bool{} // what ties pods -> its workloads
		for _, n := range p.nodes {
			for w := range workloadsOn(in.quietPods[n.Name]) {
				workloads[w] = ""
			}
			for _, pod := range in.quietPods[n.Name] {
				if where := selectorText(pod.NodeSelector); where != "" && pod.WorkloadType != "daemonset" {
					key := pod.Namespace + "\n" + where
					if pinned[key] == nil {
						pinned[key] = map[string]bool{}
					}
					pinned[key][pod.WorkloadName] = true
				}
			}
		}
		if len(workloads) > 0 {
			item.Evidence = append(item.Evidence, runs+names(sortedKeysOf(workloads))+".")
		} else {
			item.Evidence = append(item.Evidence, "Only DaemonSets run there now.")
		}
		list := pinnedText(pinned)
		item.Evidence = append(item.Evidence, list[:min(len(list), maxNames)]...)
		item.Evidence = append(item.Evidence, "That is now: if jobs come and go, they need the node while they run. What always runs there keeps it between them.")
		items = append(items, item)
	}
	return items
}

// pinnedText is a sentence for each namespace and what its pods ask of a node.
// CI runners are a workload each: named one by one they say the same many times.
func pinnedText(pinned map[string]map[string]bool) []string {
	var out []string
	for _, key := range sortedKeysOf(pinned) {
		namespace, where, _ := strings.Cut(key, "\n")
		if workloads := sortedKeysOf(pinned[key]); len(workloads) == 1 {
			out = append(out, namespace+"/"+workloads[0]+onlyRunsOn+where+".")
		} else {
			out = append(out, fmt.Sprintf("%d workloads of %s"+onlyRunOn+"%s.", len(workloads), namespace, where))
		}
	}
	return out
}

// selectorText is the labels a pod asks of its node, without those that only
// say which system or processor it was built for.
func selectorText(selector map[string]string) string {
	var out []string
	for k, v := range selector {
		if strings.HasSuffix(k, "kubernetes.io/os") || strings.HasSuffix(k, "kubernetes.io/arch") {
			continue
		}
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}
