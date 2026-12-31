package api

import (
	"fmt"
	"log"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

// newPools is the NodePools with nodes that started in the last 24 hours, as
// those for CI jobs or a peak do: they may come and go. The value is true when
// all its nodes did, false when only some.
func newPools(pools []kubernetes.NodePoolInfo, now time.Time) map[string]bool {
	out := map[string]bool{}
	for _, p := range pools {
		fresh := 0
		for _, n := range p.ActualNodes {
			if created, err := time.Parse(time.RFC3339, n.CreationTime); err == nil && now.Sub(created) < newNodeAge {
				fresh++
			}
		}
		if fresh > 0 {
			out[p.Name] = fresh == len(p.ActualNodes)
		}
	}
	return out
}

// poolAverages is how many nodes the pools had on the last whole days, the
// hours without one counted. A pool that is in none of them is left out: it may
// be a new one that stays.
func (s *Server) poolAverages(pools map[string]bool, now time.Time) map[string]*recommender.PoolAverage {
	if s.costHistory == nil || len(pools) == 0 {
		return nil
	}
	now = now.UTC()
	rows, err := s.costHistory.Rows(now.AddDate(0, 0, -costPeriodDays).Format(costhistory.DayLayout), now.AddDate(0, 0, -1).Format(costhistory.DayLayout))
	if err != nil {
		log.Printf("cost history: the nodes of the last days could not be read: %v", err)
		return nil
	}
	hours, days := recordedDays(rows)
	if len(days) == 0 {
		return nil
	}
	p, by := costPeriod(rows, hours, days)
	out := map[string]*recommender.PoolAverage{}
	for name, all := range pools {
		if nodes := by[moveKey{costhistory.Free, "", name}][1]; nodes > 0 {
			out[name] = &recommender.PoolAverage{Nodes: nodes, From: p.From, To: p.To, Some: !all}
		}
	}
	return out
}

// setAverages marks the pools that had fewer nodes than now, and works out what
// they save for that average. When some of the nodes stay, the cost of the average
// is compared with nodes that hold all the pods of now: careful, as part of them
// may leave with the nodes that came for them.
func setAverages(recs []recommender.NodePoolCapacityRecommendation, averages map[string]*recommender.PoolAverage) {
	for i := range recs {
		r := &recs[i]
		known := averages[r.NodePoolName]
		if known == nil || known.Nodes >= float64(r.CurrentNodes) || known.Some && float64(r.CurrentNodes)-known.Nodes < 0.5 {
			continue
		}
		a := *known
		r.Average = &a
		if !r.HasRecommendation {
			continue
		}
		usual := r.CurrentCost * ranShare(*r)
		save := usual - r.RecommendedCost*neededShare(*r)
		if a.Some && save < usual*recommender.MinSavingsPercent/100 {
			dropSaving(r)
			continue
		}
		a.SavePerMonth = save * hoursPerMonth
		if usual > 0 {
			a.SavePercent = save / usual * 100
		}
	}
}

// dropSaving is for a pool that is only cheaper to run on other nodes while it
// has more nodes than usual.
func dropSaving(r *recommender.NodePoolCapacityRecommendation) {
	r.HasRecommendation = false
	r.RecommendedNodes, r.RecommendedInstanceTypes, r.RecommendedCost = r.CurrentNodes, r.CurrentInstanceTypes, r.CurrentCost
	r.RecommendedTotalCPU, r.RecommendedTotalMemory = r.CurrentCPUCapacity, r.CurrentMemoryCapacity
	r.CostSavings, r.CostSavingsPercent = 0, 0
	r.AlternativeInstanceTypes, r.Patch, r.Risk, r.RiskReasons, r.Interruption = nil, nil, "", nil, ""
	r.Reasoning = fmt.Sprintf("It had %.2g nodes on average from %s to %s and has %d now, as some came in the last day. No nodes that hold its pods of now are at least %.0f%% cheaper than that average.",
		r.Average.Nodes, r.Average.From, r.Average.To, r.CurrentNodes, recommender.MinSavingsPercent)
}

// ranShare is the part of its nodes of now a pool had on average; 1 when it
// does not come and go.
func ranShare(r recommender.NodePoolCapacityRecommendation) float64 {
	if r.Average == nil || r.CurrentNodes == 0 {
		return 1
	}
	return min(1, r.Average.Nodes/float64(r.CurrentNodes))
}

// neededShare is the part of the month other nodes would be needed.
func neededShare(r recommender.NodePoolCapacityRecommendation) float64 {
	if r.Average != nil && r.Average.Some {
		return 1
	}
	return ranShare(r)
}

func savesPerMonth(r recommender.NodePoolCapacityRecommendation) float64 {
	if r.Average != nil && r.HasRecommendation {
		return r.Average.SavePerMonth
	}
	return r.CostSavings * hoursPerMonth
}

func savesPercent(r recommender.NodePoolCapacityRecommendation) float64 {
	if r.Average != nil && r.HasRecommendation {
		return r.Average.SavePercent
	}
	return r.CostSavingsPercent
}

// averageNote says what the amount is for; "" when it is for the nodes of now.
func averageNote(r recommender.NodePoolCapacityRecommendation) string {
	if r.Average == nil {
		return ""
	}
	nodes := fmt.Sprintf("%.2g on average from %s to %s, %d now", r.Average.Nodes, r.Average.From, r.Average.To, r.CurrentNodes)
	if r.Average.Some {
		return fmt.Sprintf("Some of its nodes came in the last day: %s. The amount is what that average costs, less nodes that hold all its pods of now.", nodes)
	}
	return fmt.Sprintf("Its nodes come and go: %s. The amount is for that average.", nodes)
}
