package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/recommender"
)

// pricedReport is a cluster with two nodes of one type, one of another and a
// node whose price is a guess.
func pricedReport(big, spot, balancer float64) *CostReport {
	node := func(name, instance, capacity string, perHour float64, source recommender.PricingSource) TopologyNode {
		n := costNode("general", perHour*hoursPerMonth, costPod("shop", name, 5, 50, nil))
		n.InstanceType, n.PricedAs, n.CostSource = instance, capacity, string(source)
		return n
	}
	r := buildCosts([]TopologyNode{
		node("a", "big", "on-demand", big, recommender.PricingSourceScaleway), node("b", "big", "on-demand", big, recommender.PricingSourceScaleway),
		node("c", "small", "spot", spot, recommender.PricingSourceSpotMarket), node("d", "guessed", "spot", big, recommender.PricingSourceSpotEstimate),
	}, nil)
	addLoadBalancers(r, balancedLoadBalancers(), map[string]float64{"network": balancer})
	return r
}

func TestPriceChanges(t *testing.T) {
	var rows []costhistory.Row
	now := time.Date(2030, 1, 5, 12, 0, 0, 0, time.UTC)
	for d := 1; d <= 4; d++ {
		big, spot := 1.0, 0.100
		if d > 2 {
			big, spot = 1.25, 0.05
		}
		day := time.Date(2030, 1, d, 23, 59, 0, 0, time.UTC)
		rows = append(rows, costRows(pricedReport(big, spot, 0.02), day, 24*time.Hour)...)
	}
	h := buildCostHistory(rows, now)
	if len(h.Prices) != 2 {
		t.Fatalf("prices = %+v", h.Prices)
	}
	big, small := h.Prices[0], h.Prices[1]
	if big.What != "on-demand" || big.Type != "big" || !near(big.Before, 1) || !near(big.After, 1.25) || !near(big.Units, 2) || !near(big.Change, 0.5*hoursPerMonth) {
		t.Errorf("big = %+v", big)
	}
	if small.What != "spot" || !near(small.Change, -0.05*hoursPerMonth) {
		t.Errorf("small = %+v", small)
	}
	// The guessed node costs more too, and is no price: the change has it.
	if got := h.After.CostPerMonth - h.Before.CostPerMonth; !near(got, (0.5-0.05+0.25)*hoursPerMonth) {
		t.Errorf("change = %v", got)
	}
	var b strings.Builder
	changeText(&b, h, func(v float64) string { return fmt.Sprintf("$%.2f", v) })
	wantAll(t, b.String(), "Because prices changed, not the cluster: +$328.50, big +$365.00 (+25%), Spot small -$36.50 (-50%).", "What moved it most:")
	// They are in no sum.
	if s := buildSpent(rows, spentFilter{}, now, lastDays(now, 7)); !near(s.Cost, h.Before.CostPerMonth*48/hoursPerMonth+h.After.CostPerMonth*48/hoursPerMonth) || len(s.Namespaces) != 2 {
		t.Errorf("spent %v, namespaces %v", s.Cost, s.Namespaces)
	}
	if h := buildCostHistory(rows[:0], now); h.Prices != nil {
		t.Errorf("without days: %+v", h.Prices)
	}
}

func TestPriceRises(t *testing.T) {
	var rows []costhistory.Row
	for d, big := range []float64{1, 1, 1.1} { // the last day is part old, part new
		rows = append(rows, costRows(pricedReport(big, 0.1+float64(d), 0.02), time.Date(2030, 1, d+1, 23, 59, 0, 0, time.UTC), 24*time.Hour)...)
	}
	at := func(perHour float64, source recommender.PricingSource) nodePrice {
		return func(string, string) (float64, string, bool) { return perHour, string(source), true }
	}
	got := priceRises(rows, at(1.25, recommender.PricingSourceScaleway))
	if len(got) != 1 || got[0].name != "big" || !near(got[0].before, 1) || got[0].now != 1.25 || got[0].last != "2030-01-02" || !near(got[0].units, 2) {
		t.Fatalf("rises = %+v", got)
	}
	items := buildAttention(attentionInput{now: time.Now(), currency: "€", priceRises: got})
	if len(items) != 1 || items[0].Kind != "price-rise" || items[0].Title != "The list price of big went up 25%" || !near(items[0].CostPerHour, 0.5) || !strings.Contains(strings.Join(items[0].Evidence, " "), "big: €1.25 an hour now, €1 until 2030-01-02. About €365 more a month for the 2 that ran on average.") {
		t.Errorf("items = %+v", items)
	}
	more := append([]priceRise{{name: "small", before: 1, now: 1.1, last: "2030-01-02", units: 1}}, got...)
	if items := buildAttention(attentionInput{now: time.Now(), priceRises: more}); len(items) != 1 || items[0].Title != "The list prices of 2 node types went up, big by 25%" {
		t.Errorf("two of them: %+v", items)
	}
	for name, price := range map[string]nodePrice{"the same": at(1, recommender.PricingSourceScaleway), "lower": at(0.5, recommender.PricingSourceScaleway), "a guess": at(9, recommender.PricingSourceSpotEstimate), "none": nil} {
		if got := priceRises(rows, price); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := (&Server{}).readPriceRises(time.Now(), nil); got != nil {
		t.Errorf("without a history: %+v", got)
	}
}
