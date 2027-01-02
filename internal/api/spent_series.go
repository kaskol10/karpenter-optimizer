package api

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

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
	s := spentLines(rows, f, days)
	if s != nil {
		s.Namespaces = s.Namespaces[:min(len(s.Namespaces), spentSeriesMax)]
		s.Workloads = s.Workloads[:min(len(s.Workloads), spentSeriesMax)]
	}
	return s
}

// spentLines is spentSeries with everyone in it.
func spentLines(rows []costhistory.Row, f spentFilter, days []SpentDay) *SpentSeries {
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

// dearest is all lines, those that cost the most over all the days first.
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
	out := make([]SpentLine, len(all))
	for i := range out {
		out[i] = all[i].line
	}
	return out
}

// mostOfIt is the share from which a namespace is shown as its workloads, as in
// the charts (MOST_OF_IT in frontend/src/lib/costs.js).
const mostOfIt = 0.6

// oneNamespace is true when one namespace is most of what the days cost, and
// has more than one workload to tell apart.
func (s *SpentSeries) oneNamespace(days []SpentDay) bool {
	if len(s.Namespaces) == 0 {
		return false
	}
	all, held, inside := 0.0, 0.0, 0
	for i, d := range days {
		all += d.Cost
		held += s.Namespaces[0].Days[i]
	}
	for _, w := range s.Workloads {
		if w.Namespace == s.Namespaces[0].Namespace {
			inside++
		}
	}
	return inside > 1 && held >= all*mostOfIt
}

const (
	spentTextDays = 31 // the last ones, a line each
	spentTextWho  = 3  // named for each of them
)

// spentDaysText says what each day cost and who cost the most on that day, which
// need not be who cost the most over all of them. By workload when the filter
// already says the namespace or the names, or when one namespace is most of it.
func spentDaysText(rows []costhistory.Row, f spentFilter, days []SpentDay, today string, money func(float64) string) string {
	s := spentLines(rows, f, days)
	if s == nil {
		return ""
	}
	lines := s.Namespaces
	if f.namespace != "" || f.find != nil || s.oneNamespace(days) {
		lines = s.Workloads
	}
	type part struct {
		name string
		cost float64
	}
	var b strings.Builder
	shown, empty, older := 0, 0, 0
	for i := len(days) - 1; i >= 0; i-- {
		d := days[i]
		if d.Hours <= 0 {
			empty++
			continue
		}
		if shown == spentTextDays {
			older++
			continue
		}
		shown++
		fmt.Fprintf(&b, "- %s: %s", d.Day, money(d.Cost))
		switch {
		case d.Day == today:
			fmt.Fprintf(&b, " so far, %.0f hours recorded", d.Hours)
		case d.Hours < 23.5:
			fmt.Fprintf(&b, " in the %.0f hours recorded", d.Hours)
		}
		var parts []part
		for _, l := range lines {
			name := l.Namespace
			if l.Name != "" || l.Kind != "" {
				name = spentName(SpentRow{Kind: l.Kind, Namespace: l.Namespace, Name: l.Name})
			}
			parts = append(parts, part{name, l.Days[i]})
		}
		if s.Free != nil {
			parts = append(parts, part{"free room on nodes", s.Free[i]})
		}
		if len(parts) > 1 {
			slices.SortStableFunc(parts, func(a, b part) int { return cmp.Compare(b.cost, a.cost) })
			rest, said := d.Cost, []string{}
			for _, p := range parts[:min(len(parts), spentTextWho)] {
				if p.cost >= 0.005 {
					said = append(said, p.name+" "+money(p.cost))
					rest -= p.cost
				}
			}
			if rest >= 0.005 && len(said) > 0 {
				said = append(said, "everything else "+money(rest))
			}
			if len(said) > 0 {
				b.WriteString(" (" + strings.Join(said, ", ") + ")")
			}
		}
		b.WriteString("\n")
	}
	if shown == 0 {
		return ""
	}
	if older > 0 {
		fmt.Fprintf(&b, "...and %s before them\n", count(older, "day"))
	}
	if empty > 0 {
		fmt.Fprintf(&b, "Nothing was recorded on %s.\n", count(empty, "other day"))
	}
	return "Day by day in UTC, the last one first, with who cost the most on it:\n" + b.String()
}
