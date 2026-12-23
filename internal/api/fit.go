package api

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

// fitRequest is what one pod would ask for. GPUs are whole cards;
// GPUMemoryGiB is a slice of one card. Only one of the two is set.
type fitRequest struct {
	CPU, MemoryGiB float64
	GPUs           int
	GPUMemoryGiB   float64
}

// nodeFit is how many copies of the pod a node has room for.
type nodeFit struct {
	node, arch string
	copies     int
	// uncertain copies would go on a card that may already be taken: a pod
	// there does not say which card it is on.
	uncertain int
	// tolerations are the taints the pod would have to tolerate.
	tolerations []string
}

// fitResult says where a pod fits now and, if nowhere, what stands in the way.
type fitResult struct {
	nodes    []nodeFit      // with room, the most first, without taints before with
	tooSmall map[string]int // what is missing -> nodes
	skipped  int            // nodes that are down, cordoned or being removed
	unknown  int            // nodes whose free room is not known
}

// fitPods looks for room by what pods request, as the scheduler does.
func fitPods(nodes []TopologyNode, req fitRequest) fitResult {
	res := fitResult{tooSmall: map[string]int{}}
	for _, n := range nodes {
		if n.NotReady != nil || n.Unschedulable || n.LeavingSince != "" {
			res.skipped++
			continue
		}
		if n.PodsUnknown || n.CPUUsage == nil || n.MemoryUsage == nil {
			res.unknown++
			continue
		}
		cpu := copiesIn(n.CPUUsage.Allocatable-n.CPUUsage.Used, req.CPU)
		memory := copiesIn(n.MemoryUsage.Allocatable-n.MemoryUsage.Used, req.MemoryGiB)
		gpu, maybe := math.MaxInt32, 0
		if req.GPUs > 0 || req.GPUMemoryGiB > 0 {
			gpu, maybe = gpuCopies(n, req)
		}
		var missing []string
		if cpu == 0 {
			missing = append(missing, "CPU")
		}
		if memory == 0 {
			missing = append(missing, "memory")
		}
		if gpu == 0 && maybe == 0 {
			missing = append(missing, "GPU")
		}
		if len(missing) > 0 {
			res.tooSmall[strings.Join(missing, " and ")]++
			continue
		}
		room := min(cpu, memory)
		fit := nodeFit{node: n.Name, arch: n.Architecture, copies: min(room, gpu)}
		fit.uncertain = min(room-fit.copies, maybe)
		for _, t := range n.Taints {
			if t.Effect == "NoSchedule" || t.Effect == "NoExecute" {
				fit.tolerations = append(fit.tolerations, taintText(t))
			}
		}
		res.nodes = append(res.nodes, fit)
	}
	sort.SliceStable(res.nodes, func(i, j int) bool {
		a, b := res.nodes[i], res.nodes[j]
		if (len(a.tolerations) == 0) != (len(b.tolerations) == 0) {
			return len(a.tolerations) == 0
		}
		return a.copies > b.copies
	})
	return res
}

func taintText(t kubernetes.Taint) string {
	if t.Value == "" {
		return t.Key
	}
	return fmt.Sprintf("%s=%s", t.Key, t.Value)
}

// copiesIn is how many times want goes into free; a zero want never limits.
func copiesIn(free, want float64) int {
	if want <= 0 {
		return math.MaxInt32
	}
	return int(math.Max(0, math.Floor(free/want+1e-9)))
}

// gpuCopies is how many copies fit on the node's cards, and how many more
// would if the pods whose card is not known are somewhere else.
func gpuCopies(n TopologyNode, req fitRequest) (sure, maybe int) {
	cards := int(math.Round(n.GPUCapacity))
	if cards <= 0 {
		return 0, 0
	}
	perCard := n.GPUMemTotalMiB / float64(cards)
	used := map[string]float64{} // by card, from HAMi placements
	wholeCards, floating := 0, false
	for _, p := range n.Pods {
		switch {
		case len(p.GPUDevices) > 0:
			for _, d := range p.GPUDevices {
				key := d.UUID
				if key == "" {
					key = fmt.Sprintf("idx-%d", d.Index)
				}
				used[key] += float64(d.MemoryMiB)
			}
		case p.Requests.GPU <= 0 && p.Requests.GPUMemMiB <= 0:
		case n.HamiDetected && p.Requests.GPUMemMiB > 0:
			floating = true // a slice of some card, not said which
		default:
			wholeCards += max(1, int(math.Round(p.Requests.GPU)))
		}
	}
	empty := max(0, cards-len(used)-wholeCards)

	if req.GPUs > 0 {
		if floating && empty > 0 {
			return (empty - 1) / req.GPUs, empty/req.GPUs - (empty-1)/req.GPUs
		}
		return empty / req.GPUs, 0
	}
	if perCard <= 0 {
		return 0, 0 // card memory unknown
	}
	want := req.GPUMemoryGiB * 1024
	for _, u := range used {
		sure += copiesIn(perCard-u, want)
	}
	onEmpty := empty * copiesIn(perCard, want)
	if floating {
		return sure, onEmpty
	}
	return sure + onEmpty, 0
}
