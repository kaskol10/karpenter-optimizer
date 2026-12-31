package api

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// tightShare: with less than this part of the other nodes left free, the pods
// of a node only just fit there.
const tightShare = 0.05

// TightFit is a node whose pods fit on the others by a hair.
type TightFit struct {
	Node string `json:"node"`
	// Resource is the one there is the least room of: "cpu" in cores, or
	// "memory" in GiB. Its pods need Need of it, and the others have Free.
	Resource string  `json:"resource"`
	Need     float64 `json:"need"`
	Free     float64 `json:"free"`
	// JobsInTheWay: with the jobs that run now they do not fit.
	JobsInTheWay bool `json:"jobsInTheWay,omitempty"`
	// Lower is the workloads on these nodes that would give back the most of it
	// with requests that fit their use.
	Lower []LowerRequest `json:"lower"`
}

// LowerRequest is what a workload would give back on some nodes.
type LowerRequest struct {
	Namespace string  `json:"namespace"`
	Name      string  `json:"name"`
	Less      float64 `json:"less"`
}

// tightFits looks at the nodes that could go (names, from nodesToSpare with
// jobs) for those whose pods leave next to nothing free on the others. changes
// is what requests that fit would change, by "namespace/pod".
func tightFits(nodes []TopologyNode, names []string, jobs, changes map[string][2]float64) []TightFit {
	if len(names) == 0 {
		return nil
	}
	type sum struct{ room, free, need [2]float64 }
	sums := map[spareGroup]*sum{}
	less := map[spareGroup]map[[2]string][2]float64{}
	for i := range nodes {
		n := &nodes[i]
		if !spareable(n) {
			continue
		}
		key, gone := groupOf(n), slices.Contains(names, n.Name)
		if sums[key] == nil {
			sums[key], less[key] = &sum{}, map[[2]string][2]float64{}
		}
		s := sums[key]
		if !gone {
			for r, v := range [2]float64{n.CPUUsage.Allocatable, n.MemoryUsage.Allocatable} {
				s.room[r] += v
				s.free[r] += v
			}
		}
		for _, p := range n.Pods {
			pod := p.Namespace + "/" + p.Name
			if _, job := jobs[pod]; job || gone && p.WorkloadType == "daemonset" {
				continue
			}
			name := p.WorkloadName
			if name == "" {
				name = p.Name
			}
			w, d := [2]string{p.Namespace, name}, changes[pod]
			back := less[key][w]
			for r, ask := range [2]float64{p.Requests.CPUCores, p.Requests.MemoryGiB} {
				if gone {
					s.need[r] += ask
				} else {
					s.free[r] -= ask
				}
				back[r] -= d[r]
			}
			less[key][w] = back
		}
	}
	_, now := nodesToSpare(nodes, nil)
	var out []TightFit
	for i := range nodes {
		n := &nodes[i]
		if !spareable(n) || !slices.Contains(names, n.Name) {
			continue
		}
		s := sums[groupOf(n)]
		left := func(r int) float64 { return (s.free[r] - s.need[r]) / s.room[r] }
		r, t := 0, TightFit{Node: n.Name, Resource: "cpu", JobsInTheWay: !slices.Contains(now.Names, n.Name), Lower: []LowerRequest{}}
		if s.room[0] <= 0 || s.room[1] <= 0 {
			continue
		}
		if left(1) < left(0) {
			r, t.Resource = 1, "memory"
		}
		if left(r) >= tightShare {
			continue
		}
		t.Need, t.Free = s.need[r], s.free[r]
		for w, back := range less[groupOf(n)] {
			if back[r] >= 0.05 {
				t.Lower = append(t.Lower, LowerRequest{Namespace: w[0], Name: w[1], Less: back[r]})
			}
		}
		sort.Slice(t.Lower, func(i, j int) bool {
			a, b := t.Lower[i], t.Lower[j]
			if a.Less != b.Less {
				return a.Less > b.Less
			}
			return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
		})
		t.Lower = t.Lower[:min(len(t.Lower), 3)]
		out = append(out, t)
	}
	return out
}

// text says how tight it is and, when the use is known, what gives room.
func (t TightFit) text(known bool) string {
	amount, what := milliCores, "CPU"
	if t.Resource == "memory" {
		amount, what = mebibytes, "memory"
	}
	s := fmt.Sprintf("They only just fit, so make room first: the pods of %s request %s of %s, and the other nodes of its zone have %s free", shortNode(t.Node), amount(t.Need), what, amount(t.Free))
	if t.JobsInTheWay {
		s += ", less while jobs run"
	}
	s += "."
	if !known || len(t.Lower) == 0 {
		return s
	}
	var list []string
	for _, l := range t.Lower {
		list = append(list, fmt.Sprintf("%s/%s (%s less)", l.Namespace, l.Name, amount(l.Less)))
	}
	return s + fmt.Sprintf(" These request far more %s than they use: %s.", what, strings.Join(list, ", "))
}
