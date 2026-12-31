package api

import (
	"fmt"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

// FittedPool is a NodePool with other nodes, once its pods request what fits
// their use. Lowering requests alone rarely frees a node: what is left can have
// another shape, such as little CPU and much memory.
type FittedPool struct {
	Name           string   `json:"name"`
	Nodes          int      `json:"nodes"`
	InstanceTypes  []string `json:"instanceTypes"` // "m6g.xlarge (4)"
	CostPerMonth   float64  `json:"costPerMonth"`
	ToNodes        int      `json:"toNodes"`
	ToType         string   `json:"toType"`
	ToCostPerMonth float64  `json:"toCostPerMonth"`
	SavePerMonth   float64  `json:"savePerMonth"`
	// AlreadyPerMonth is the part that other nodes save with the requests of today.
	AlreadyPerMonth float64 `json:"alreadyPerMonth"`
	// PodsPerNode is how many pods each of those nodes would have to take when
	// that is more than MaxPods, what they take by default or by setting. 0 when
	// it is not.
	PodsPerNode int      `json:"podsPerNode,omitempty"`
	MaxPods     int      `json:"maxPods,omitempty"`
	Risks       []string `json:"risks"`
}

// nodeChange is what requests that fit change on a node.
type nodeChange struct {
	cpu, memory float64 // added to what its pods request
	pods        kubernetes.NodePodRequests
}

// fitOnNodes adds the changes ("namespace/pod" to CPU and memory) up by node.
// The pods of jobs stay as they are: they need room while they run.
func fitOnNodes(nodes []TopologyNode, changes map[string][2]float64) map[string]nodeChange {
	out := map[string]nodeChange{}
	for i := range nodes {
		n := &nodes[i]
		if n.PodsUnknown {
			continue
		}
		var f nodeChange
		for _, p := range n.Pods {
			d := changes[p.Namespace+"/"+p.Name]
			if p.WorkloadType == "job" {
				d = [2]float64{}
			}
			cpu, memory := max(p.Requests.CPUCores+d[0], 0), max(p.Requests.MemoryGiB+d[1], 0)
			f.cpu += cpu - p.Requests.CPUCores
			f.memory += memory - p.Requests.MemoryGiB
			if p.WorkloadType == "daemonset" {
				f.pods.DaemonSetCPU += cpu
				f.pods.DaemonSetMemory += memory
				f.pods.DaemonSets++
				continue
			}
			f.pods.Others++
			f.pods.LargestCPU = max(f.pods.LargestCPU, cpu)
			f.pods.LargestMemory = max(f.pods.LargestMemory, memory)
		}
		out[n.Name] = f
	}
	return out
}

// fittedPools is the NodePools as they would be with those changes. A node that
// came since stays as it is.
func fittedPools(pools []kubernetes.NodePoolInfo, onNode map[string]nodeChange) []kubernetes.NodePoolInfo {
	out := make([]kubernetes.NodePoolInfo, len(pools))
	for i, pool := range pools {
		nodes := make([]kubernetes.NodeInfo, len(pool.ActualNodes))
		for j, n := range pool.ActualNodes {
			if f, ok := onNode[n.Name]; ok && n.CPUUsage != nil && n.MemoryUsage != nil {
				cpu, memory := *n.CPUUsage, *n.MemoryUsage
				cpu.Used, memory.Used = max(cpu.Used+f.cpu, 0), max(memory.Used+f.memory, 0)
				n.CPUUsage, n.MemoryUsage, n.Pods = &cpu, &memory, f.pods
			}
			nodes[j] = n
		}
		pool.ActualNodes = nodes
		out[i] = pool
	}
	return out
}

// poolsThatFit is the NodePools where requests that fit make other nodes save
// more than they already would.
func poolsThatFit(sized savingsResult) []FittedPool {
	already := map[string]float64{}
	for _, r := range sized.recs {
		if r.HasRecommendation {
			already[r.NodePoolName] = savesPerMonth(r)
		}
	}
	out := []FittedPool{}
	for _, r := range sized.fitted {
		p := FittedPool{
			Name: r.NodePoolName, Nodes: r.CurrentNodes, InstanceTypes: r.CurrentInstanceTypes, CostPerMonth: r.CurrentCost * ranShare(r) * hoursPerMonth,
			AlreadyPerMonth: already[r.NodePoolName], Risks: append([]string{}, r.RiskReasons...),
		}
		cost := 0.0
		switch m := r.MorePods; {
		case m != nil:
			p.ToNodes, p.ToType, cost = m.Nodes, m.InstanceType, m.Cost
			p.PodsPerNode, p.MaxPods = m.Pods, m.MaxPods
			p.Risks = []string{fmt.Sprintf("Fewer nodes: losing one takes %.0f%% of the pool, now %.0f%%.", 100/float64(m.Nodes), 100/float64(max(r.CurrentNodes, 1)))}
			if m.Nodes >= r.CurrentNodes {
				p.Risks = []string{}
			}
		case r.HasRecommendation && len(r.RecommendedInstanceTypes) > 0:
			p.ToNodes, p.ToType, cost = r.RecommendedNodes, r.RecommendedInstanceTypes[0], r.RecommendedCost
		default:
			continue
		}
		p.ToCostPerMonth = cost * ranShare(r) * hoursPerMonth
		if note := averageNote(r); note != "" {
			p.Risks = append(p.Risks, note)
		}
		p.SavePerMonth = p.CostPerMonth - p.ToCostPerMonth
		if p.SavePerMonth-p.AlreadyPerMonth >= minSaving {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SavePerMonth > out[j].SavePerMonth })
	return out
}

// text says what the pool could run on.
func (p FittedPool) text() string {
	s := fmt.Sprintf("With requests that fit, %d × %s would have the CPU and memory for the pods of NodePool %s, instead of %s.", p.ToNodes, p.ToType, p.Name, strings.Join(p.InstanceTypes, ", "))
	if p.PodsPerNode > 0 {
		s += fmt.Sprintf(" Each would have to take %d pods, more than the %d it takes: the limit of pods per node has to go up too (maxPods, on EKS with prefix delegation).", p.PodsPerNode, p.MaxPods)
	}
	return s
}

func fittedPoolSaving(p FittedPool, days int, held []HeldNode) Saving {
	x := Saving{
		Kind: "right-size-pool", Title: "Requests that fit, then other nodes for NodePool " + p.Name, PerMonth: p.SavePerMonth,
		How:    p.text() + " Change the requests first, then the nodes.",
		Mind:   []string{fmt.Sprintf("Read from %s of use. A peak that did not happen in that time is not seen.", count(days, "whole day"))},
		Action: "See the requests", Path: "/optimize/requests",
	}
	if p.AlreadyPerMonth >= minSaving {
		x.Mind = append(x.Mind, fmt.Sprintf("%.0f%% of it needs no other requests: see the cheaper nodes for this NodePool.", p.AlreadyPerMonth/p.SavePerMonth*100))
	}
	x.Mind = append(x.Mind, p.Risks...)
	if n, all := heldIn(held, p.Name); n > 0 {
		x.Mind = append(x.Mind, fmt.Sprintf("Karpenter cannot move %d of its %s now: see Disruptions.", n, count(all, "node")))
	}
	return x
}

// lessWhenFitted warns about a cheaper setup that counts on requests which are
// too low: "" when requests that fit leave as much of the saving.
func lessWhenFitted(r recommender.NodePoolCapacityRecommendation, fitted []recommender.NodePoolCapacityRecommendation) string {
	for _, f := range fitted {
		if f.NodePoolName != r.NodePoolName || f.CostSavings*hoursPerMonth > r.CostSavings*hoursPerMonth-minSaving {
			continue
		}
		left := "nothing would be left of it"
		if f.HasRecommendation {
			left = fmt.Sprintf("%.0f%% of it would be left", f.CostSavings/r.CostSavings*100)
		}
		return "Some of its pods use more than they request: with requests that fit, " + left + ". See Requests."
	}
	return ""
}
