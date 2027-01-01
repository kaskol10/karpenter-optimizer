package api

import (
	"cmp"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
)

const (
	// minPriceMove is from when a price is another one: under it is rounding.
	minPriceMove = 0.01
	// priceBalancer is what the history calls a load balancer; a node is there by
	// its capacity type.
	priceBalancer = "balancer"
	onDemand      = "on-demand"
)

// unitPrice is what one node type or load balancer type costs an hour, and how
// many of them there are. Guessed prices are not here.
type unitPrice struct {
	what, name string // what is priceBalancer or the capacity type of a node
	perHour    float64
	units      float64
}

// PriceChange is a price that was another one in the days before. Spot prices
// move all the time; list prices hardly ever.
type PriceChange struct {
	What string `json:"what"` // spot, on-demand, reserved or balancer
	Type string `json:"type"` // of the node or load balancer
	// Before and After are the average price of an hour of one.
	Before float64 `json:"before"`
	After  float64 `json:"after"`
	// Units is how many of them there were on average in the last days.
	Units float64 `json:"units"`
	// Change is what it makes in a month for that many.
	Change float64 `json:"change"`
}

func (r *CostReport) addPrice(what, name string, perHour, units float64) {
	for i, p := range r.prices {
		if p.what == what && p.name == name {
			// Load balancers and nodes of one type cost the same everywhere here.
			r.prices[i].units += units
			return
		}
	}
	r.prices = append(r.prices, unitPrice{what, name, perHour, units})
}

// priceRows is the prices of a report for the history.
func priceRows(r *CostReport, day string, hours float64) []costhistory.Row {
	var rows []costhistory.Row
	for _, p := range r.prices {
		rows = append(rows,
			costhistory.Row{Day: day, Kind: costhistory.Price, Namespace: p.what, Name: p.name, Units: p.perHour * p.units * hours},
			costhistory.Row{Day: day, Kind: costhistory.Priced, Namespace: p.what, Name: p.name, Units: p.units * hours})
	}
	return rows
}

// priceSum is the money and the hours of something with a price.
type priceSum struct{ money, hours float64 }

func (p priceSum) perHour() float64 {
	if p.hours <= 0 {
		return 0
	}
	return p.money / p.hours
}

// pricesOn adds up the prices of some days by what and name.
func pricesOn(rows []costhistory.Row, in func(day string) bool) map[[2]string]priceSum {
	out := map[[2]string]priceSum{}
	for _, r := range rows {
		k := [2]string{r.Namespace, r.Name}
		p := out[k]
		switch {
		case !in(r.Day):
			continue
		case r.Kind == costhistory.Price:
			p.money += r.Units
		case r.Kind == costhistory.Priced:
			p.hours += r.Units
		default:
			continue
		}
		out[k] = p
	}
	return out
}

// priceChanges compares the prices of two periods, the largest effect first.
// What was not there in both has no price to compare. sampled is the recorded
// hours of the last days.
func priceChanges(rows []costhistory.Row, beforeDays, afterDays []string, sampled float64) []PriceChange {
	before := pricesOn(rows, func(d string) bool { return slices.Contains(beforeDays, d) })
	var out []PriceChange
	for k, after := range pricesOn(rows, func(d string) bool { return slices.Contains(afterDays, d) }) {
		old, now := before[k].perHour(), after.perHour()
		if old <= 0 || now <= 0 || sampled <= 0 || math.Abs(now-old) < old*minPriceMove {
			continue
		}
		c := PriceChange{What: k[0], Type: k[1], Before: old, After: now, Units: after.hours / sampled}
		c.Change = (now - old) * c.Units * hoursPerMonth
		if math.Abs(c.Change) >= minMove {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b PriceChange) int {
		if x, y := math.Abs(a.Change), math.Abs(b.Change); x != y {
			if x > y {
				return -1
			}
			return 1
		}
		return strings.Compare(a.What+"/"+a.Type, b.What+"/"+b.Type)
	})
	return out
}

// priceName is what has the price.
func priceName(what, name string) string {
	switch what {
	case priceBalancer:
		return "load balancer " + name
	case "spot":
		return "Spot " + name
	}
	return name
}

// priceText says which part of a change is not the cluster's doing.
func priceText(h *CostHistory, money func(float64) string) string {
	if len(h.Prices) == 0 {
		return ""
	}
	sum, parts := 0.0, []string{}
	for _, p := range h.Prices {
		sum += p.Change
		if len(parts) < maxNames {
			parts = append(parts, fmt.Sprintf("%s %s (%+.0f%%)", priceName(p.What, p.Type), signed(p.Change, money), (p.After/p.Before-1)*100))
		}
	}
	return fmt.Sprintf("Because prices changed, not the cluster: %s, %s.\n", signed(sum, money), strings.Join(parts, ", "))
}

func signed(v float64, money func(float64) string) string {
	if v < 0 {
		return "-" + money(-v)
	}
	return "+" + money(v)
}

// priceRise is a list price that is higher than some days ago.
type priceRise struct {
	name        string
	before, now float64
	last        string  // the last day at the old price
	units       float64 // how many ran on average since the first day
}

// priceRises compares the list price of now of each node type with the one of
// the first day it was recorded on. Spot prices are left out: they always move.
func priceRises(rows []costhistory.Row, price nodePrice) []priceRise {
	if price == nil {
		return nil
	}
	var days []string
	hours := 0.0
	for _, r := range rows {
		if r.Kind == costhistory.Hours {
			hours += r.Units
			if !slices.Contains(days, r.Day) {
				days = append(days, r.Day)
			}
		}
	}
	slices.Sort(days)
	byDay := map[string]map[[2]string]priceSum{}
	for _, d := range days {
		byDay[d] = pricesOn(rows, func(day string) bool { return day == d })
	}
	var out []priceRise
	for k, all := range pricesOn(rows, func(string) bool { return true }) {
		if k[0] != onDemand || hours <= 0 {
			continue
		}
		now, source, ok := price(k[1], onDemand)
		if !ok || estimatedPrice(source) {
			continue
		}
		x := priceRise{name: k[1], now: now, units: all.hours / hours}
		for _, d := range days {
			p := byDay[d][k].perHour()
			if p <= 0 {
				continue
			}
			if x.before == 0 {
				x.before = p
			}
			if p <= x.before*(1+minPriceMove) {
				x.last = d
			}
		}
		if x.before > 0 && now > x.before*(1+minPriceMove) {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(a, b priceRise) int { return strings.Compare(a.name, b.name) })
	return out
}

func (s *Server) readPriceRises(now time.Time, price nodePrice) []priceRise {
	if s.costHistory == nil {
		return nil
	}
	now = now.UTC()
	rows, err := s.costHistory.Rows(now.AddDate(0, 0, -costPeriodDays).Format(costhistory.DayLayout), now.Format(costhistory.DayLayout))
	if err != nil {
		log.Printf("cost history: the prices of the last days could not be read: %v", err)
		return nil
	}
	return priceRises(rows, price)
}

func (r priceRise) perMonth() float64 { return (r.now - r.before) * r.units * hoursPerMonth }

// priceRiseItems is one item for all of them, the largest effect first.
func priceRiseItems(in attentionInput) []AttentionItem {
	rises := slices.Clone(in.priceRises)
	slices.SortStableFunc(rises, func(a, b priceRise) int { return cmp.Compare(b.perMonth(), a.perMonth()) })
	sum, evidence := 0.0, []string{}
	for _, r := range rises {
		sum += r.perMonth()
		if len(evidence) < maxNames {
			evidence = append(evidence, fmt.Sprintf("%s: %s%.4g an hour now, %s%.4g until %s. About %s%s more a month for the %.2g that ran on average.", r.name, in.currency, r.now, in.currency, r.before, r.last, in.currency, whole(r.perMonth()), r.units))
		}
	}
	if sum < minSaving {
		return nil
	}
	top := rises[0]
	title := fmt.Sprintf("The list price of %s went up %.0f%%", top.name, (top.now/top.before-1)*100)
	if len(rises) > 1 {
		title = fmt.Sprintf("The list prices of %d node types went up, %s by %.0f%%", len(rises), top.name, (top.now/top.before-1)*100)
	}
	return []AttentionItem{{
		ID: "price-rise", Kind: "price-rise", Severity: severityInfo, Basis: basisEstimated, Title: title,
		Evidence:    append(evidence, "A price agreed with the provider may be another one."),
		CostPerHour: sum / hoursPerMonth, Action: "See the costs", Path: "/cluster/costs",
	}}
}

// priced says whether the price of a node is one that somebody asks, and not a
// guess: going from a guess to a price would look like a change.
func priced(n *TopologyNode) bool {
	return n.CostPerHour != nil && n.InstanceType != "" && n.PricedAs != "" && !estimatedPrice(n.CostSource)
}
