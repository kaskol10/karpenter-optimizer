package api

import (
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestHeldNodes(t *testing.T) {
	node := func(name, pool string, monthly float64) TopologyNode {
		n := costNode(pool, monthly, costPod("shop", "db", 5, 50, nil))
		n.Name = name
		return n
	}
	leaving := node("leaving", "web", 10)
	leaving.LeavingSince = "2026-01-01T00:00:00Z"
	unpriced := node("unpriced", "web", 0)
	unpriced.CostPerHour = nil
	got := heldNodes([]TopologyNode{node("cheap", "web", 40), unpriced, node("dear", "web", 100), node("managed", "", 70), leaving},
		map[string][]kubernetes.NodeHold{
			"dear":    {{Kind: kubernetes.HoldFits}, {Kind: kubernetes.HoldBudget, Object: "shop/db"}},
			"managed": {{Kind: kubernetes.HoldBudget}},
		})
	if len(got) != 3 || got[0].Name != "dear" || got[1].Name != "cheap" || got[2].Name != "unpriced" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Why != kubernetes.HoldBudget || len(got[0].Holds) != 2 {
		t.Errorf("dear = %+v", got[0])
	}
	if got[0].CostPerMonth == nil || !near(*got[0].CostPerMonth, 100) || got[0].FreePerMonth == nil || !near(*got[0].FreePerMonth, 50) {
		t.Errorf("dear costs %v, %v free", got[0].CostPerMonth, got[0].FreePerMonth)
	}
	if got[1].Why != "" || got[1].Holds == nil {
		t.Errorf("cheap = %+v", got[1])
	}
	if got[2].CostPerMonth != nil || got[2].FreePerMonth != nil {
		t.Errorf("unpriced = %+v", got[2])
	}
}
