package api

import (
	"fmt"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// wholeUse is how much of the recorded hours of a day has to say what was used.
// The day of an upgrade does for a part of it, and would look wasteful.
const wholeUse = 0.95

// usedRows is how much of their cost the workloads of a namespace really used.
func usedRows(ns NamespaceCost, day string, hours float64) []costhistory.Row {
	var rows []costhistory.Row
	for _, w := range ns.Workloads {
		for kind, perMonth := range map[string]float64{costhistory.Used: w.UsedPerMonth, costhistory.Unmeasured: w.UnmeasuredPerMonth} {
			if perMonth > 0 && w.CostPerMonth > 0 {
				rows = append(rows, costhistory.Row{Day: day, Kind: kind, Namespace: ns.Name, Name: w.Name, Units: perMonth / hoursPerMonth * hours})
			}
		}
	}
	return rows
}

// spentUse is what workloads really used, by day and workload.
type spentUse struct {
	days                     map[string]bool // that say it for all their hours
	used, unmeasured, shared map[costhistory.Row]float64
}

func useOf(rows []costhistory.Row) spentUse {
	u := spentUse{days: map[string]bool{}, used: map[costhistory.Row]float64{}, unmeasured: map[costhistory.Row]float64{}, shared: map[costhistory.Row]float64{}}
	hours, said := map[string]float64{}, map[string]float64{}
	for _, r := range rows {
		k := costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}
		switch r.Kind {
		case costhistory.Hours:
			hours[r.Day] += r.Units
		case costhistory.Used:
			if r.Namespace == "" && r.Name == "" {
				said[r.Day] += r.Units
				continue
			}
			u.used[k] += r.Units
		case costhistory.Unmeasured:
			u.unmeasured[k] += r.Units
		case sharedRoom:
			u.shared[k] += r.Units
		}
	}
	for day, h := range said {
		u.days[day] = h > 0 && h >= hours[day]*wholeUse
	}
	return u
}

// of is how much of a row of the history has a known use, and that use. Free
// room that was shared is not held by the workload, so it is in neither.
func (u spentUse) of(r costhistory.Row) (measured, used float64) {
	if r.Kind != costhistory.Workload || !u.days[r.Day] {
		return 0, 0
	}
	k := costhistory.Row{Day: r.Day, Namespace: r.Namespace, Name: r.Name}
	measured = r.Cost - u.shared[k] - u.unmeasured[k]
	if measured <= r.Cost/1e6 {
		return 0, 0
	}
	return measured, min(u.used[k], measured)
}

// usedIn is how much of what each workload held on those days has a known use,
// and that use, as rates per month over all of them.
func usedIn(rows []costhistory.Row, hours map[string]float64, days []string) (measured, used map[moveKey]float64) {
	measured, used = map[moveKey]float64{}, map[moveKey]float64{}
	in, sampled := map[string]bool{}, 0.0
	for _, d := range days {
		in[d] = true
		sampled += hours[d]
	}
	use := useOf(rows)
	for _, r := range rows {
		if m, u := use.of(r); m > 0 && in[r.Day] {
			k := moveKey{r.Kind, r.Namespace, r.Name}
			measured[k] += m / sampled * hoursPerMonth
			used[k] += u / sampled * hoursPerMonth
		}
	}
	return measured, used
}

// wellKnown is from which part of what was held a share of it speaks for all.
// Under it the amount it is of is said too: the disk of a model on a GPU nobody
// measures would speak for the GPU.
const wellKnown = 0.9

// spentKnown adds up what workloads held, without shared free room, and how much
// of that has a known use.
type spentKnown struct{ held, measured, used float64 }

func (k *spentKnown) add(r SpentRow) {
	if r.Kind == costhistory.Workload {
		k.held += r.Cost - r.FreeCost
		k.measured += r.MeasuredCost
		k.used += r.UsedCost
	}
}

// part is how much was really used, for a line that says the cost.
func (k spentKnown) part(money func(float64) string) string {
	switch {
	case k.measured <= 0:
		return ""
	case k.measured < k.held*wellKnown:
		return fmt.Sprintf(" (%s really used of the %s with a known use)", sharePercent(k.used, k.measured), money(k.measured))
	}
	return fmt.Sprintf(" (%s really used)", sharePercent(k.used, k.measured))
}

// usedText is usedNote in the frontend's lib/spend.js.
func (s *CostSpent) usedText(money func(float64) string) string {
	var all spentKnown
	for _, r := range s.Rows {
		all.add(r)
	}
	if all.measured <= 0 {
		return ""
	}
	of, rest := "what they held", ""
	if all.measured < all.held*wellKnown {
		of, rest = fmt.Sprintf("the %s they held with a known use", money(all.measured)), fmt.Sprintf(" Of the other %s it is not known.", money(all.held-all.measured))
	}
	text := fmt.Sprintf("Workloads really used %s of %s: CPU and memory they requested, GPUs for the time these worked, and volumes as far as they are full.%s", sharePercent(all.used, all.measured), of, rest)
	for _, d := range s.Days {
		if d.Hours > 0 {
			if s.UsedFrom > d.Day {
				text += fmt.Sprintf(" That is of the days from %s on.", s.UsedFrom)
			}
			break
		}
	}
	return text + "\n"
}
