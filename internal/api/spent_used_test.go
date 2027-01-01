package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
)

func TestSpentUsed(t *testing.T) {
	now := time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)
	report := &CostReport{Namespaces: []NamespaceCost{{Name: "shop", Workloads: []WorkloadCost{
		{Name: "web", CostSplit: CostSplit{CostPerMonth: 730, UsedPerMonth: 146, IdlePerMonth: 584}},
		{Name: "half", CostSplit: CostSplit{CostPerMonth: 730, UsedPerMonth: 365, UnmeasuredPerMonth: 365}},
		{Name: "blind", CostSplit: CostSplit{CostPerMonth: 73, UnmeasuredPerMonth: 73}},
		{Name: "asleep", CostSplit: CostSplit{CostPerMonth: 73, IdlePerMonth: 73}},
	}}}, FreeRoom: []FreeRoom{{NodePool: "general", CostPerMonth: 146, Nodes: 1}}}
	last := costRows(report, now.Add(-time.Second), 24*time.Hour)
	// The day before, a version that says the use ran for the last 6 hours only.
	rows := costRows(report, now.AddDate(0, 0, -1).Add(-time.Second), 6*time.Hour)
	for _, r := range costRows(report, now.AddDate(0, 0, -1).Add(-time.Second), 18*time.Hour) {
		if r.Kind != costhistory.Used && r.Kind != costhistory.Unmeasured {
			rows = append(rows, r)
		}
	}
	rows = append(rows, last...)
	want := map[string][2]float64{"web": {24, 4.8}, "half": {12, 12}, "blind": {0, 0}, "asleep": {2.4, 0}}
	for _, share := range []bool{false, true} {
		asked := rows
		if share {
			asked = shareFree(rows)
		}
		s := buildSpent(asked, spentFilter{}, now, spentPeriod{now.AddDate(0, 0, -2), now.AddDate(0, 0, -1)})
		if s.UsedFrom != "2030-01-06" || !near(s.Cost, 48*2.4) {
			t.Errorf("share %v: used from %q, cost %v", share, s.UsedFrom, s.Cost)
		}
		for _, r := range s.Rows {
			if w := want[r.Name]; !near(r.MeasuredCost, w[0]) || !near(r.UsedCost, w[1]) {
				t.Errorf("share %v: %s used %v of %v, want %v", share, r.Name, r.UsedCost, r.MeasuredCost, w)
			}
		}
		text := spentText(s, "", "$", "/")
		wantAll(t, text, "Workloads really used 44% of the $38 they held with a known use", "Of the other $67 it is not known.", "That is of the days from 2030-01-06 on.", "shop/web: $", "(20% really used of the $24 with a known use)", "(100% really used of the $12 with a known use)")
		whole := buildSpent(asked, spentFilter{}, now, spentPeriod{now.AddDate(0, 0, -1), now.AddDate(0, 0, -1)})
		wantAll(t, spentText(whole, "", "$", "/"), "(20% really used)", "(0% really used)", "(100% really used of the $12 with a known use)")
		if strings.Contains(text, "blind: $4.80 (") {
			t.Errorf("a use that is not measured is in: %s", text)
		}
	}
	// Half of the time nobody knows, which is not the same as not used.
	for _, h := range recordedPeriod(rows).Holders {
		if w := want[h.Name]; !near(h.MeasuredPerMonth, w[0]/48*hoursPerMonth) || !near(h.UsedPerMonth, w[1]/48*hoursPerMonth) {
			t.Errorf("recorded %s = %+v, want %v a day", h.Name, h, w)
		}
	}
	var csv strings.Builder
	if err := spentCSV(&csv, rows, spentFilter{}, "USD"); err != nil {
		t.Fatal(err)
	}
	wantAll(t, csv.String(), "2030-01-06,workload,shop,web,24.000000,USD,0.00,24.0,0.000000,,recorded,24.000000,4.800000\n", "2030-01-06,workload,shop,blind,2.400000,USD,0.00,24.0,0.000000,,recorded,,\n")
	if s := buildSpent(spentTestRows("2030-01-06"), spentFilter{}, now, spentPeriod{now.AddDate(0, 0, -1), now.AddDate(0, 0, -1)}); s.UsedFrom != "" || s.usedText(func(float64) string { return "" }) != "" {
		t.Errorf("a day that does not say it: %q %q", s.UsedFrom, s.usedText(func(float64) string { return "" }))
	}
}
