package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/usage"
)

func TestCostsText(t *testing.T) {
	r := buildCosts([]TopologyNode{
		costNode("general", 100,
			costPod("shop", "web", 4, 20, &usage.PodUsage{CPUCores: 1, MemoryGiB: 10}), // holds 30, uses 10
			costPod("tools", "ci", 2, 0, nil)),                                         // holds 10, not measured
	}, nil)
	r.UsageWindow = "p95 over 24h"
	r.Notes = []string{"A note."}

	text, err := costsText(r, nil, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "about $100 a month", "$100 for 1 node.\n", "- $10 (10%) really used", "- $20 (20%) requested and not used", "- $10 (10%) requested, use not measured",
		"- $60 (60%) free room", "- shop: $30 ($10 really used, $20 not used)\n", "- tools: $10 ($10 not measured)\n", "- general: $60 of the $100 its 1 node costs",
		"two whole days", "not the bill", "p95 over 24h", "A note.", "/cluster/costs")
	if strings.Contains(text, "volumes no pod uses") {
		t.Errorf("names a part that is empty:\n%s", text)
	}

	h := &CostHistory{
		Before: &CostPeriod{From: "2030-01-01", To: "2030-01-02", CostPerMonth: 90}, After: &CostPeriod{From: "2030-01-03", To: "2030-01-04", CostPerMonth: 100},
		Moves: []CostMove{
			{Kind: costhistory.Workload, Namespace: "shop", Name: "web", Change: 15, UnitsBefore: 2, UnitsAfter: 3.5},
			{Kind: costhistory.Free, Name: "general", Change: -4, UnitsBefore: 1, UnitsAfter: 1},
			{Kind: costhistory.Volumes, Namespace: "tools", Change: -1, UnitsBefore: 1},
			{Kind: costhistory.Unsplit, Change: 0.5},
		},
	}
	text, _ = costsText(r, h, "", "$", noLink)
	wantAll(t, text, "From 2030-01-03 to 2030-01-04 it cost $100 a month, against $90", "- shop/web: +$15 (2 to 3.5 pods on average)", "- free room, general: -$4.00", "- volumes no pod uses, tools: -$1.00", "- nodes of unknown size: +$0.50\n")

	if strings.Contains(text, "in part") || strings.Contains(text, "stayed the same") {
		t.Errorf("whole days and a new total need no note:\n%s", text)
	}

	swap := &CostHistory{
		Days:   []CostDay{{Day: "2029-12-31", Hours: 3}, {Day: "2030-01-01", Hours: 17}, {Day: "2030-01-02", Hours: 24}, {Day: "2030-01-03", Hours: 9}},
		Before: &CostPeriod{From: "2030-01-01", To: "2030-01-01", CostPerMonth: 100}, After: &CostPeriod{From: "2030-01-02", To: "2030-01-02", CostPerMonth: 100.5},
		Moves: []CostMove{{Kind: costhistory.Workload, Namespace: "shop", Name: "old", Change: -40}, {Kind: costhistory.Workload, Namespace: "shop", Name: "new", Change: 41}},
	}
	text, _ = costsText(r, swap, "", "$", noLink)
	wantAll(t, text, "Recorded only in part: 1 day, so", "The total stayed the same, but $40 a month moved")

	text, _ = costsText(r, h, "shop", "$", noLink)
	wantAll(t, text, "Namespace shop holds about $30 of the $100", "- web, 1 pod: $30 ($10 really used, $20 not used), uses 1.00 of 4.00 cores and 10.0 of 20.0 GiB of memory requested\n", "namespace=shop")
	if _, err := costsText(r, nil, "nope", "$", noLink); err == nil || !strings.Contains(err.Error(), "shop, tools") {
		t.Errorf("unknown namespace: %v", err)
	}
	if _, err := costsText(buildCosts(nil, nil), nil, "", "$", noLink); err == nil {
		t.Error("no prices gives an answer")
	}
}

func TestCostsTextFootprintAndKeeps(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "web", 4, 20, nil), costPod("tools", "ci", 2, 0, nil))}, nil)
	r.carbon = &CarbonReport{CarbonSplit: CarbonSplit{KgPerMonth: 5}, Workloads: []WorkloadCarbon{
		{Namespace: "shop", Name: "web", CarbonSplit: CarbonSplit{KgPerMonth: 1.5}},
		{Namespace: "tools", Name: "ci", CarbonSplit: CarbonSplit{KgPerMonth: 0.04}},
	}}
	r.Namespaces[0].Workloads[0].Keeps = &NodesToSpare{Nodes: 1, CostPerMonth: 60}
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "- shop: $30 ($30 not measured), 1.5 kg CO2e\n", "- tools: $10 ($10 not measured), <0.1 kg CO2e\n")
	text, _ = costsText(r, nil, "shop", "$", noLink)
	wantAll(t, text, "1.5 of 5.0 kg CO2e a month", ", 1.5 kg CO2e. Without it 1 node could go, about $60 a month\n")
}

func TestCostsTextUnpricedVolumes(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "web", 0.05, 0, nil))}, nil)
	r.UnpricedVolumes = 3
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "$100 for 1 node. 3 volumes are not in it, without a known price.", "(<1%) requested, use not measured")
	r.StoragePerMonth = 5
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "$100 for 1 node and $5.00 for volumes.")
}

func TestCostsTextUnusedVolumes(t *testing.T) {
	r := buildCosts(nil, nil)
	r.CostPerMonth, r.UnusedVolumesPerMonth = 8, 8
	r.Namespaces = []NamespaceCost{{Name: "old", UnusedVolumes: 2, UnusedVolumesPerMonth: 8}}
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "- old: $8.00\n", "$8.00 (100%) volumes no pod uses")
	text, _ = costsText(r, nil, "old", "$", noLink)
	wantAll(t, text, "2 volumes are not used by any pod: $8.00")
}

func TestCostsTextSpotGuess(t *testing.T) {
	guessed := costNode("general", 40, costPod("shop", "web", 1, 10, nil))
	guessed.CostSource = "spot-estimate"
	r := buildCosts([]TopologyNode{guessed, costNode("other", 60)}, nil)
	// $40 is 40% of $100 on demand: $20 to $50, and $60 of the other node.
	if g := r.SpotGuess; g == nil || g.Nodes != 1 || !near(g.LowPerMonth, 80) || !near(g.HighPerMonth, 110) {
		t.Fatalf("guess = %+v", r.SpotGuess)
	}
	r.SpotGuess.MarketOff = true
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "likely between $80 and $110: the market price of 1 Spot node is not known", "count as 40% of their on-demand price, and most types cost 20% to 50%", "Set SPOT_MARKET_URL")
	if r := buildCosts([]TopologyNode{guessed, costNode("other", 6000)}, nil); r.SpotGuess != nil {
		t.Errorf("a guess that hardly moves the total is named: %+v", r.SpotGuess)
	}
}

func TestCostsTextPace(t *testing.T) {
	gpu := costNode("gpu", 900)
	gpu.CreationTime = time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	old := costNode("general", 100, costPod("shop", "web", 1, 10, nil))
	old.CreationTime = time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	r := buildCosts([]TopologyNode{gpu, old}, nil)
	const isNew, ran = "$900 of it is for 1 node started in the last 24 hours", "It really ran at $400 a month over the 7 whole days recorded from 2030-01-01 to 2030-01-07"
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, isNew)
	r.Recorded = &CostPeriod{From: "2030-01-01", To: "2030-01-07", Days: 7, CostPerMonth: 400}
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, ran)
	if strings.Contains(text, "started in the last 24 hours") {
		t.Errorf("a recorded week already says it:\n%s", text)
	}
	for i := range 10 {
		r.Recorded.Holders = append(r.Recorded.Holders, CostHolder{Kind: "workload", Namespace: "ai", Name: fmt.Sprintf("model-%d", i), CostPerMonth: 40})
	}
	r.Recorded.Holders[0].UsedPerMonth, r.Recorded.Holders[0].MeasuredPerMonth = 10, 40
	r.Recorded.Holders[1] = CostHolder{Kind: "free", CostPerMonth: 100}
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "at $400 a month in all", "- ai/model-0: $40 (10%) (25% really used)\n- free room, nodes without a NodePool: $100 (25%)", "- and 2 more\n", "Who holds it now, by namespace")
	r.Recorded.CostPerMonth, r.Recorded.Holders = 980, nil
	text, _ = costsText(r, nil, "", "$", noLink)
	if strings.Contains(text, "really ran") {
		t.Errorf("names a difference that is too small:\n%s", text)
	}
}

// Volumes are paid for while the pods that use them wait for a node.
func TestCostsTextWithoutPods(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "web", 5, 50, nil))}, nil)
	model := WorkloadCost{Name: "model"}
	model.CostPerMonth = 8
	r.Namespaces = append(r.Namespaces, NamespaceCost{Name: "ai", Workloads: []WorkloadCost{model, {Name: "free"}}})
	text, err := costsText(r, nil, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "1 workload is without a pod on a node now, but $8.00 a month goes to the volumes: ai/model.\n")
}
