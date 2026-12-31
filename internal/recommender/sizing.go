package recommender

import (
	"context"
	"math"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

// Sizing rules. A setup is a number of nodes of one instance type that holds
// what the pool's pods need, DaemonSets on every node included.
const (
	// sizingHeadroom is spare room on top of what the pods need.
	sizingHeadroom = 1.10
	// minNodesKept keeps replicas apart: a pool is never packed on fewer nodes
	// than this unless it already runs on fewer.
	minNodesKept = 3
	// MinSavingsPercent is the smallest saving worth replacing nodes for.
	MinSavingsPercent = 5.0
	// alternativeMaxExtraCost is how much more than the best type another type
	// may cost and still be listed as an alternative.
	alternativeMaxExtraCost = 1.15
	maxAlternatives         = 9
)

// interruptionPenalty makes a Spot type that AWS takes back often compete at a
// higher price, by interruption band. It only affects the ranking; the costs
// shown are the real prices. A judgement, not a measurement: a type in the top
// band has to be about a third cheaper than a calm one to win.
var interruptionPenalty = [...]float64{0, 0.05, 0.10, 0.20, 0.35}

// unknownInterruptionPenalty is for types the Spot market does not list.
const unknownInterruptionPenalty = 0.10

// usageSource reads what pods really use (usage.Collector); may be nil.
type usageSource interface {
	Get(context.Context) *usage.Snapshot
}

// SetUsageSource lets sizing look at real usage. It is optional: without it,
// pools are sized from what their pods request.
func (r *Recommender) SetUsageSource(u usageSource) {
	r.usage = u
}

// poolDemand is what a pool has to hold.
type poolDemand struct {
	cpu, memory float64 // pods other than DaemonSets, before headroom
	// DaemonSet pods run on every node, so each new node loses this much.
	daemonCPU, daemonMemory float64
	// The largest single pod: it must fit on one node.
	podCPU, podMemory float64
	// How many pods there are besides DaemonSets, and how many of those a node
	// carries. podLimit is how many a node takes when that is a setting; 0 when
	// it follows from the instance type.
	pods, daemonPods, podLimit int
	// What the pods use, when known; 0 otherwise.
	usedCPU, usedMemory float64
	usageWindow         string
	// rules are the NodePool's own limits on its instance types.
	rules instanceRules
	// skip says why the pool must not be sized; empty when it can be.
	skip string
}

// demandOf sums what the nodes' pods need: what they request, or what they use
// if that is more. Requests are the floor because the scheduler places pods by
// them, whatever they use.
func demandOf(nodes []kubernetes.NodeInfo, snap *usage.Snapshot) poolDemand {
	var d poolDemand
	var requestedCPU, requestedMemory, daemonCPU, daemonMemory float64
	for _, n := range nodes {
		switch {
		case n.GPUCapacity > 0:
			d.skip = "GPU nodes are not resized: CPU and memory do not say which GPU the pods need."
		case n.PodsUnknown || n.CPUUsage == nil || n.MemoryUsage == nil:
			d.skip = "The pods of some nodes could not be read, so the pool cannot be sized safely."
		}
		if d.skip != "" {
			return d
		}
		requestedCPU += n.CPUUsage.Used
		requestedMemory += n.MemoryUsage.Used
		daemonCPU += n.Pods.DaemonSetCPU
		daemonMemory += n.Pods.DaemonSetMemory
		d.daemonCPU = math.Max(d.daemonCPU, n.Pods.DaemonSetCPU)
		d.daemonMemory = math.Max(d.daemonMemory, n.Pods.DaemonSetMemory)
		d.pods += n.Pods.Others
		d.daemonPods = max(d.daemonPods, n.Pods.DaemonSets)
		if n.MaxPods > 0 && n.MaxPods != podsOnType(n.InstanceType) && (d.podLimit == 0 || n.MaxPods < d.podLimit) {
			d.podLimit = n.MaxPods
		}
		d.podCPU = math.Max(d.podCPU, n.Pods.LargestCPU)
		d.podMemory = math.Max(d.podMemory, n.Pods.LargestMemory)
		if snap != nil {
			d.usageWindow = snap.Window
			for _, name := range n.PodNames {
				u := snap.Pods[name]
				d.usedCPU += u.CPUCores
				d.usedMemory += u.MemoryGiB
			}
		}
	}
	d.cpu = math.Max(0, math.Max(requestedCPU, d.usedCPU)-daemonCPU)
	d.memory = math.Max(0, math.Max(requestedMemory, d.usedMemory)-daemonMemory)
	return d
}

// podsOnType is how many pods EKS lets run on an instance type by default: as
// many as its network interfaces have addresses for.
func podsOnType(instanceType string) int {
	family, size, _ := strings.Cut(instanceType, ".")
	burstable := strings.HasPrefix(family, "t")
	switch size {
	case "nano", "micro":
		return 4
	case "small":
		return 11
	case "medium":
		if burstable {
			return 17
		}
		return 8
	case "large":
		if burstable {
			return 35
		}
		return 29
	case "xlarge", "2xlarge", "3xlarge":
		return 58
	}
	return 234
}

// podsOn is how many pods a node of a type takes in this pool.
func (d poolDemand) podsOn(instanceType string) int {
	if d.podLimit > 0 {
		return d.podLimit
	}
	return podsOnType(instanceType)
}

// podsEach is how many pods each of so many nodes would have to take.
func (d poolDemand) podsEach(nodes int) int {
	return ceil(float64(d.pods)*sizingHeadroom/float64(nodes)) + d.daemonPods
}

// nodesForPods is how many nodes of a type take the pods; 0 when the
// DaemonSets alone fill one.
func (d poolDemand) nodesForPods(instanceType string) int {
	free := d.podsOn(instanceType) - d.daemonPods
	if free <= 0 {
		return 0
	}
	return max(ceil(float64(d.pods)*sizingHeadroom/float64(free)), 1)
}

// ceil does not take 110.00000000000001 for more than 110.
func ceil(v float64) int { return int(math.Ceil(v - 1e-9)) }

// allocatable estimates what is left for pods on a node of this size, after
// what EKS and the kubelet reserve and the memory the hypervisor takes.
func allocatable(vcpu, memoryGiB float64) (cpu, memory float64) {
	reserved := 0.06*math.Min(vcpu, 1) +
		0.01*math.Min(math.Max(vcpu-1, 0), 1) +
		0.005*math.Min(math.Max(vcpu-2, 0), 2) +
		0.0025*math.Max(vcpu-4, 0)
	maxPods := 58.0
	if vcpu >= 16 {
		maxPods = 234
	}
	// 255 MiB + 11 MiB per possible pod, and the 100 MiB eviction threshold;
	// 7.5% is Karpenter's own default for the memory a VM does not see.
	reservedGiB := (255 + 11*maxPods + 100) / 1024
	return math.Max(0, vcpu-reserved), math.Max(0, memoryGiB*0.925-reservedGiB)
}

// setup is a number of nodes of one type that holds a poolDemand.
type setup struct {
	fewTypes     string // see NodePoolCapacityRecommendation
	instanceType string
	nodes        int
	cpu, memory  float64 // allocatable, all nodes
	cost         float64
	source       PricingSource
	score        float64 // cost with the interruption penalty
	alternatives []string
	// more is a cheaper setup that only the limit of pods per node rules out.
	more *MorePods
}

// MorePods is a setup with the CPU and memory for all pods of a NodePool, on
// nodes that would have to take more pods than they do.
type MorePods struct {
	InstanceType string
	Nodes        int
	Cost         float64 // per hour
	Pods         int     // each node would have to take
	MaxPods      int     // each node takes
}

// nodesFor is how many nodes of a type hold the demand; 0 when a node cannot
// hold the largest pod.
func (d poolDemand) nodesFor(cpu, memory float64, minNodes int) int {
	freeCPU, freeMemory := cpu-d.daemonCPU, memory-d.daemonMemory
	if freeCPU <= 0 || freeMemory <= 0 || d.podCPU > freeCPU || d.podMemory > freeMemory {
		return 0
	}
	n := math.Ceil(math.Max(d.cpu*sizingHeadroom/freeCPU, d.memory*sizingHeadroom/freeMemory))
	return max(int(n), minNodes, 1)
}

// cheapestSetup finds the cheapest type for the demand, with interruptions
// taken into account, and the types that could stand in for it. spotShare is
// the part of the nodes priced as Spot (0 to 1). With marketOnly, types whose
// Spot price would be a guess are left out: next to real prices the guess is
// usually the lowest, and would win for that reason alone.
func (r *Recommender) cheapestSetup(ctx context.Context, d poolDemand, architecture string, spotShare float64, minNodes int, marketOnly bool) (setup, bool) {
	var setups []setup
	var more *MorePods
	types, fewTypes := r.getCandidateInstanceTypes(architecture, math.Max(d.cpu, 1), math.Max(d.memory, 1))
	for _, it := range types {
		vcpu, memoryGiB := r.estimateInstanceCapacity(it)
		if !d.rules.allow(it, vcpu, memoryGiB) {
			continue
		}
		cpu, memory := allocatable(vcpu, memoryGiB)
		n := d.nodesFor(cpu, memory, minNodes)
		if n == 0 {
			continue
		}
		perNode, source, ok := r.blendedPrice(ctx, it, spotShare)
		if !ok || (marketOnly && source == PricingSourceSpotEstimate) {
			continue
		}
		forPods := d.nodesForPods(it)
		if cost := perNode * float64(n); (forPods == 0 || forPods > n) && (more == nil || cost < more.Cost) {
			more = &MorePods{InstanceType: it, Nodes: n, Cost: cost, Pods: d.podsEach(n), MaxPods: d.podsOn(it)}
		}
		if forPods == 0 {
			continue
		}
		n = max(n, forPods)
		cost := perNode * float64(n)
		setups = append(setups, setup{
			instanceType: it, nodes: n, cpu: cpu * float64(n), memory: memory * float64(n),
			cost: cost, source: source, score: cost * (1 + spotShare*r.interruptionPenalty(it)),
		})
	}
	if len(setups) == 0 {
		return setup{fewTypes: fewTypes, more: more}, false
	}
	sort.Slice(setups, func(i, j int) bool {
		if setups[i].score != setups[j].score {
			return setups[i].score < setups[j].score
		}
		return setups[i].instanceType < setups[j].instanceType
	})
	best := setups[0]
	best.fewTypes, best.more = fewTypes, more
	for _, s := range setups[1:] {
		if len(best.alternatives) == maxAlternatives {
			break
		}
		// Only types that do the same job one for one.
		if s.nodes == best.nodes && s.cost <= best.cost*alternativeMaxExtraCost {
			best.alternatives = append(best.alternatives, s.instanceType)
		}
	}
	return best, true
}

// hasSpotPrices is true when the Spot market prices any of these nodes' types,
// so the market is being read and candidates can be held to it.
func (r *Recommender) hasSpotPrices(nodes []kubernetes.NodeInfo) bool {
	if r.spotMarket == nil {
		return false
	}
	for _, n := range nodes {
		if offer, ok := r.spotMarket.Lookup(n.InstanceType); ok && offer.PricePerHour > 0 {
			return true
		}
	}
	return false
}

// blendedPrice is the hourly price of one node with part of the pool on Spot.
func (r *Recommender) blendedPrice(ctx context.Context, instanceType string, spotShare float64) (float64, PricingSource, bool) {
	total, source := 0.0, PricingSourceUnknown
	for _, part := range []struct {
		capacityType string
		share        float64
	}{{"spot", spotShare}, {"on-demand", 1 - spotShare}} {
		if part.share <= 0 {
			continue
		}
		res, _ := r.estimateCostWithSource(ctx, []string{instanceType}, part.capacityType, 1)
		if res.Source == PricingSourceUnknown || res.Cost <= 0 {
			return 0, PricingSourceUnknown, false
		}
		total += res.Cost * part.share
		source = CombinePricingSources(source, res.Source)
	}
	return total, source, true
}

func (r *Recommender) interruptionPenalty(instanceType string) float64 {
	if r.spotMarket == nil {
		return 0
	}
	offer, ok := r.spotMarket.Lookup(instanceType)
	if !ok || offer.Band < 0 || offer.Band >= len(interruptionPenalty) {
		return unknownInterruptionPenalty
	}
	return interruptionPenalty[offer.Band]
}

// interruptionBand is a type's interruption band, or -1 when not known.
func (r *Recommender) interruptionBand(instanceType string) int {
	if r.spotMarket == nil {
		return -1
	}
	offer, ok := r.spotMarket.Lookup(instanceType)
	if !ok {
		return -1
	}
	return offer.Band
}

// interruptionLabel is a type's interruption rate ("5-10%"), or "".
func (r *Recommender) interruptionLabel(instanceType string) string {
	if r.spotMarket == nil {
		return ""
	}
	offer, ok := r.spotMarket.Lookup(instanceType)
	if !ok {
		return ""
	}
	return offer.BandLabel()
}
