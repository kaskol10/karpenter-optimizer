package api

import (
	"sort"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// spentSeriesMax is how many get a colour of their own; more cannot be told
// apart in a bar.
const spentSeriesMax = 5

// SpentLine is what a namespace or a workload cost on each of the days.
type SpentLine struct {
	Kind      string    `json:"kind,omitempty"` // of a workload, as in SpentRow
	Namespace string    `json:"namespace"`
	Name      string    `json:"name,omitempty"`
	Days      []float64 `json:"days"` // as CostSpent.Days
}

// SpentSeries is who made each day cost what it did: the ones that cost the
// most over all the days. What is left of a day is everything else.
type SpentSeries struct {
	Free       []float64   `json:"free,omitempty"` // free room on nodes, nil when there is none
	Namespaces []SpentLine `json:"namespaces"`
	Workloads  []SpentLine `json:"workloads"`
}

// spentSeries is nil for a single day: the rows say it all.
func spentSeries(rows []costhistory.Row, f spentFilter, days []SpentDay) *SpentSeries {
	if len(days) < 2 {
		return nil
	}
	at := make(map[string]int, len(days))
	for i, d := range days {
		at[d.Day] = i
	}
	s := &SpentSeries{}
	namespaces, workloads := map[moveKey]*SpentLine{}, map[moveKey]*SpentLine{}
	add := func(to map[moveKey]*SpentLine, k moveKey, day int, cost float64) {
		if to[k] == nil {
			to[k] = &SpentLine{Kind: k.kind, Namespace: k.namespace, Name: k.name, Days: make([]float64, len(days))}
		}
		to[k].Days[day] += cost
	}
	for _, r := range rows {
		day, ok := at[r.Day]
		if !ok || !isCost(r) || !f.has(r) {
			continue
		}
		if r.Kind == costhistory.Free {
			if s.Free == nil {
				s.Free = make([]float64, len(days))
			}
			s.Free[day] += r.Cost
			continue
		}
		if r.Namespace == "" {
			continue // nodes of unknown size belong to nobody
		}
		add(namespaces, moveKey{namespace: r.Namespace}, day, r.Cost)
		add(workloads, moveKey{r.Kind, r.Namespace, r.Name}, day, r.Cost)
	}
	s.Namespaces, s.Workloads = dearest(namespaces), dearest(workloads)
	return s
}

// dearest is the lines that cost the most over all the days, the first one the
// most.
func dearest(lines map[moveKey]*SpentLine) []SpentLine {
	type ranked struct {
		line SpentLine
		cost float64
	}
	all := make([]ranked, 0, len(lines))
	for _, l := range lines {
		cost := 0.0
		for _, v := range l.Days {
			cost += v
		}
		all = append(all, ranked{*l, cost})
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.cost != b.cost {
			return a.cost > b.cost
		}
		return a.line.Kind+"/"+a.line.Namespace+"/"+a.line.Name < b.line.Kind+"/"+b.line.Namespace+"/"+b.line.Name
	})
	out := make([]SpentLine, min(len(all), spentSeriesMax))
	for i := range out {
		out[i] = all[i].line
	}
	return out
}
