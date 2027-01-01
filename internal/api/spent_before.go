package api

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// beforeCoverage is how much of both periods needs a cost to compare them: with
// less, a GPU node that only runs by day would look like a change.
const beforeCoverage = 0.9

// SpentBefore is what the same cost in the period before, as long as this one.
// Its amounts are for as many hours as this one has recorded, so that a day that
// is not over does not look cheap.
type SpentBefore struct {
	From string  `json:"from"`
	To   string  `json:"to"`
	Cost float64 `json:"cost"`
	// Now is what it is compared with: the cost of this period without LeftOut.
	Now float64 `json:"now"`
	// LeftOut is the kinds that were not recorded from the start of that period.
	LeftOut []string `json:"leftOut,omitempty"`
	// Gone is what had a cost then and has none now; its Cost is of then.
	Gone []SpentRow `json:"gone,omitempty"`
	// Prices is the list prices that changed in between, of the whole cluster.
	// Spot prices always move.
	Prices []PriceChange `json:"prices,omitempty"`
	// Filled is true when days of it were worked out from Prometheus.
	Filled bool `json:"filled,omitempty"`
}

// before is the period to compare with: as many days, or the month before.
func (p spentPeriod) before(month bool) spentPeriod {
	to := p.from.AddDate(0, 0, -1)
	if month {
		return spentPeriod{p.from.AddDate(0, -1, 0), to}
	}
	return spentPeriod{p.from.AddDate(0, 0, -int(p.to.Sub(p.from).Hours()/24)-1), to}
}

// addBefore compares spent, made from rows, with the period before it, when
// both were recorded well enough.
func (s *Server) addBefore(spent *CostSpent, rows []costhistory.Row, f spentFilter, now time.Time, p spentPeriod, month bool) {
	// The hours of today so far are not those of a day.
	if spent.Hours < 24 || spent.RecordedHours < spent.Hours*beforeCoverage {
		return
	}
	old := p.before(month)
	oldRows, err := s.spentRows(old)
	if err != nil {
		log.Printf("cost history: the period before could not be read: %v", err)
		return
	}
	if spent.FreeShared {
		if !sharedAlike(oldRows, rows) {
			return
		}
		oldRows = shareFree(oldRows)
	}
	spent.compare(rows, oldRows, f, now, old)
}

// sharedAlike is whether the free room is shared by the same rule in both:
// inside each pool, or over the whole cluster.
func sharedAlike(before, after []costhistory.Row) bool {
	days, pools := map[string]bool{}, map[string]bool{}
	for _, r := range append(slices.Clone(before), after...) {
		switch r.Kind {
		case costhistory.Hours:
			days[r.Day] = true
		case costhistory.Room:
			pools[r.Day] = true
		}
	}
	return len(pools) == 0 || len(pools) == len(days)
}

func (s *CostSpent) compare(rows, oldRows []costhistory.Row, f spentFilter, now time.Time, p spentPeriod) {
	same, left := sameKinds(append(slices.Clone(oldRows), rows...))
	was := buildSpent(slices.DeleteFunc(slices.Clone(oldRows), func(r costhistory.Row) bool { return left[r.Kind] != "" }), f, now, p)
	if was.RecordedHours < was.Hours*beforeCoverage || was.ClusterCost <= 0 {
		return
	}
	b := &SpentBefore{From: was.From, To: was.To, Now: s.Cost, Filled: slices.ContainsFunc(was.Days, func(d SpentDay) bool { return d.Filled })}
	for _, kind := range lateKinds {
		if left[kind] != "" {
			b.LeftOut = append(b.LeftOut, kind)
		}
	}
	scale := s.RecordedHours / was.RecordedHours
	// Days that do not say the node groups have their free room in one row.
	groups := sharedAlike(oldRows, rows)
	then := map[moveKey]SpentRow{}
	for _, r := range was.Rows {
		r.Cost *= scale
		r.VolumesCost *= scale
		r.FreeCost *= scale
		b.Cost += r.Cost
		then[moveKey{r.Kind, r.Namespace, r.Name}] = r
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if left[r.Kind] != "" {
			b.Now -= r.Cost
			continue
		}
		if !groups && isGroupRoom(r.Kind, r.Name) {
			continue
		}
		k := moveKey{r.Kind, r.Namespace, r.Name}
		cost := then[k].Cost
		r.Before = &cost
		delete(then, k)
	}
	for _, r := range was.Rows { // in order, the most expensive first
		if r, ok := then[moveKey{r.Kind, r.Namespace, r.Name}]; ok && (groups || !isGroupRoom(r.Kind, r.Name)) {
			b.Gone = append(b.Gone, r)
		}
	}
	isBefore := func(d string) bool { return d <= was.To }
	_, whole := recordedDays(same)
	cut := slices.IndexFunc(whole, func(d string) bool { return !isBefore(d) })
	if cut > 0 {
		b.Prices = priceChanges(same, whole[:cut], whole[cut:], s.RecordedHours)
		b.Prices = slices.DeleteFunc(b.Prices, func(c PriceChange) bool { return c.What == "spot" })
	}
	s.Before = b
}

// leftOut names the kinds that are not compared.
func (b *SpentBefore) leftOut() string {
	names := map[string]string{costhistory.Balancers: "load balancers", costhistory.Internet: "internet traffic"}
	var left []string
	for _, kind := range b.LeftOut {
		left = append(left, names[kind])
	}
	return strings.Join(left, " and ")
}

// beforeText is beforeNote in the frontend's lib/spend.js.
func (s *CostSpent) beforeText(money func(float64) string) string {
	b := s.Before
	if b == nil {
		return ""
	}
	when := fmt.Sprintf("from %s to %s", b.From, b.To)
	if b.From == b.To {
		when = "on " + b.From
	}
	var t strings.Builder
	diff := b.Now - b.Cost
	switch {
	case b.Cost < 0.005:
		fmt.Fprintf(&t, "It had no cost %s.", when)
	case diff < 0.005 && diff > -0.005 || diff < b.Cost/100 && diff > -b.Cost/100:
		fmt.Fprintf(&t, "That is about the same as %s.", when)
	case diff > 0:
		fmt.Fprintf(&t, "That is %s (%.0f%%) more than %s, for the same number of hours.", money(diff), diff/b.Cost*100, when)
	default:
		fmt.Fprintf(&t, "That is %s (%.0f%%) less than %s, for the same number of hours.", money(-diff), -diff/b.Cost*100, when)
	}
	if len(b.LeftOut) > 0 {
		fmt.Fprintf(&t, " Compared without %s, not recorded then.", b.leftOut())
	}
	if b.Filled {
		t.WriteString(" Some or all of that was worked out from Prometheus.")
	}
	var prices []string
	for _, c := range b.Prices[:min(len(b.Prices), maxNames)] {
		prices = append(prices, fmt.Sprintf("%s (%+.0f%%)", priceName(c.What, c.Type), (c.After/c.Before-1)*100))
	}
	if len(prices) > 0 {
		fmt.Fprintf(&t, " List prices changed in between, which counts where it runs on them: %s.", strings.Join(prices, ", "))
	}
	return t.String() + "\n" + s.movedText(money)
}

// movedText names what changed the most.
func (s *CostSpent) movedText(money func(float64) string) string {
	type move struct {
		row  SpentRow
		diff float64
	}
	var moves []move
	for _, r := range s.Rows {
		if r.Before != nil {
			moves = append(moves, move{r, r.Cost - *r.Before})
		}
	}
	for _, r := range s.Before.Gone {
		moves = append(moves, move{r, -r.Cost})
	}
	size := func(m move) float64 { return max(m.diff, -m.diff) }
	moves = slices.DeleteFunc(moves, func(m move) bool { return size(m) < max(0.01, s.Before.Cost/100) })
	slices.SortStableFunc(moves, func(a, b move) int {
		switch {
		case size(a) > size(b):
			return -1
		case size(a) < size(b):
			return 1
		}
		return 0
	})
	if len(moves) == 0 {
		return ""
	}
	var t strings.Builder
	t.WriteString("What changed the most:\n")
	for _, m := range moves[:min(len(moves), 5)] {
		fmt.Fprintf(&t, "- %s: %s\n", spentName(m.row), signed(m.diff, money))
	}
	return t.String()
}
