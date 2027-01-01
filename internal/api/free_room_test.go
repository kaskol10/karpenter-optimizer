package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
)

// roomDay is 24 hours with a workload, and free room on a NodePool and on
// nodes without one.
func roomDay(day string, groups map[string]float64) []costhistory.Row {
	rows := []costhistory.Row{
		{Day: day, Kind: costhistory.Hours, Units: 24},
		{Day: day, Kind: costhistory.Workload, Namespace: "shop", Name: "web", Cost: 5, Units: 24},
		{Day: day, Kind: costhistory.Free, Name: "general", Cost: 1, Units: 24},
		{Day: day, Kind: costhistory.Free, Cost: 10, Units: 72},
	}
	for name, cost := range groups {
		rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Room, Name: name, Units: cost})
	}
	return rows
}

func TestSplitFree(t *testing.T) {
	for name, c := range map[string]struct {
		groups map[string]float64
		want   map[string][2]float64 // cost and units
	}{
		"a day before the groups":     {nil, map[string][2]float64{"": {10, 72}}},
		"no group known":              {map[string]float64{"": 10, "general": 1}, map[string][2]float64{"": {10, 72}}},
		"two groups":                  {map[string]float64{"": 0, "general": 1, "group/gpu": 8, "group/web": 2}, map[string][2]float64{"group/gpu": {8, 0}, "group/web": {2, 0}}},
		"one group has all the nodes": {map[string]float64{"": 0, "group/web": 10}, map[string][2]float64{"group/web": {10, 72}}},
		"a full group has no line":    {map[string]float64{"group/gpu": 10, "group/web": 0}, map[string][2]float64{"group/gpu": {10, 0}}},
		"the day of the upgrade":      {map[string]float64{"": 0, "group/gpu": 4}, map[string][2]float64{"group/gpu": {4, 0}, "": {6, 0}}},
		"never more than there was":   {map[string]float64{"group/gpu": 15, "group/web": 5}, map[string][2]float64{"group/gpu": {7.5, 0}, "group/web": {2.5, 0}}},
	} {
		got := map[string][2]float64{}
		total := 0.0
		for _, r := range splitFree(roomDay("2030-01-05", c.groups)) {
			if isCost(r) {
				total += r.Cost
			}
			if r.Kind == costhistory.Free && r.Name != "general" {
				got[r.Name] = [2]float64{r.Cost, r.Units}
			}
		}
		if !near(total, 16) {
			t.Errorf("%s: total = %v, want 16", name, total)
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		for k, want := range c.want {
			if !near(got[k][0], want[0]) || !near(got[k][1], want[1]) {
				t.Errorf("%s: %q = %v, want %v", name, k, got[k], want)
			}
		}
	}
}

func TestFreeRoomOfGroupsSpent(t *testing.T) {
	now := time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC).Add(-time.Second)
	groups := map[string]float64{"": 0, "general": 1, "group/gpu": 8, "group/web": 2}
	ask := func(before, after map[string]float64) (*CostSpent, []costhistory.Row) {
		store := costhistory.NewMemStore(costhistory.Retention{Age: 100000 * time.Hour})
		if err := store.Add(now, append(roomDay("2030-01-05", before), roomDay("2030-01-06", after)...)); err != nil {
			t.Fatal(err)
		}
		s := &Server{config: &config.Config{}, costHistory: store}
		p := spentPeriod{now.Truncate(24 * time.Hour), now.Truncate(24 * time.Hour)}
		rows, err := s.spentRows(p)
		if err != nil {
			t.Fatal(err)
		}
		spent := s.spent(rows, spentFilter{}, now.Add(time.Second), p)
		s.addBefore(spent, rows, spentFilter{}, now.Add(time.Second), p, false)
		return spent, rows
	}

	same, rows := ask(groups, groups)
	wantAll(t, spentText(same, "", "$", "/"), "free room on nodes of node group gpu", "free room on nodes of node group web", "free room on nodes of general")
	for _, r := range same.Rows {
		if r.Before == nil || !near(*r.Before, r.Cost) {
			t.Errorf("%s/%s before = %v, want %v", r.Kind, r.Name, r.Before, r.Cost)
		}
	}
	var csv strings.Builder
	if err := spentCSV(&csv, rows, spentFilter{}, "USD"); err != nil {
		t.Fatal(err)
	}
	// How many nodes each of them had is not known, which is not 0.
	wantAll(t, csv.String(), "2030-01-06,free,,group/gpu,8.000000,USD,,24.0", "2030-01-06,free,,general,1.000000,USD,1.00,24.0")

	// Days without the groups have one line: it did not go, and no group is new.
	late, _ := ask(nil, groups)
	if b := late.Before; b == nil || !near(b.Cost, 16) || !near(b.Now, 16) || len(b.Gone) != 0 {
		t.Fatalf("before = %+v", late.Before)
	}
	for _, r := range late.Rows {
		if compared := r.Before != nil; compared == strings.HasPrefix(r.Name, groupPrefix) {
			t.Errorf("%s/%s before = %v", r.Kind, r.Name, r.Before)
		}
	}

	held := recordedPeriod(roomDay("2030-01-06", groups))
	if h := held.Holders[0]; h.Name != "group/gpu" || !near(h.CostPerMonth, 8.0/24*hoursPerMonth) {
		t.Errorf("first holder = %+v", h)
	}
	if got := moveName(CostMove{Kind: costhistory.Free, Name: "group/gpu"}); got != "free room, node group gpu" {
		t.Errorf("name = %q", got)
	}
}
