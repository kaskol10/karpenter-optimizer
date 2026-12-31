package api

import (
	"fmt"
	"log"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

// newPools is the NodePools whose nodes all started in the last 24 hours: they
// may come and go, as those for CI jobs do.
func newPools(pools []kubernetes.NodePoolInfo, now time.Time) map[string]bool {
	out := map[string]bool{}
	for _, p := range pools {
		isNew := len(p.ActualNodes) > 0
		for _, n := range p.ActualNodes {
			created, err := time.Parse(time.RFC3339, n.CreationTime)
			isNew = isNew && err == nil && now.Sub(created) < 24*time.Hour
		}
		if isNew {
			out[p.Name] = true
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
	for name := range pools {
		if nodes := by[moveKey{costhistory.Free, "", name}][1]; nodes > 0 {
			out[name] = &recommender.PoolAverage{Nodes: nodes, From: p.From, To: p.To}
		}
	}
	return out
}

// setAverages marks the pools that had fewer nodes than now.
func setAverages(recs []recommender.NodePoolCapacityRecommendation, averages map[string]*recommender.PoolAverage) {
	for i := range recs {
		if a := averages[recs[i].NodePoolName]; a != nil && a.Nodes < float64(recs[i].CurrentNodes) {
			recs[i].Average = a
		}
	}
}

// ranShare is the part of its nodes of now a pool had on average; 1 when it
// does not come and go.
func ranShare(r recommender.NodePoolCapacityRecommendation) float64 {
	if r.Average == nil || r.CurrentNodes == 0 {
		return 1
	}
	return min(1, r.Average.Nodes/float64(r.CurrentNodes))
}

func savesPerMonth(r recommender.NodePoolCapacityRecommendation) float64 {
	return r.CostSavings * ranShare(r) * hoursPerMonth
}

// averageNote says what the amount is for; "" when it is for the nodes of now.
func averageNote(r recommender.NodePoolCapacityRecommendation) string {
	if r.Average == nil {
		return ""
	}
	return fmt.Sprintf("Its nodes come and go: %.2g on average from %s to %s, %d now. The amount is for that average.", r.Average.Nodes, r.Average.From, r.Average.To, r.CurrentNodes)
}
