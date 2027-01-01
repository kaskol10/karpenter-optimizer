package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
)

func beforeDay(day string, hours float64, costs map[string]float64) []costhistory.Row {
	rows := []costhistory.Row{{Day: day, Kind: costhistory.Hours, Units: hours}}
	for name, cost := range costs {
		rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Workload, Namespace: "shop", Name: name, Cost: cost, Units: hours})
	}
	return rows
}

func TestSpentBefore(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	price := func(day string, perHour float64) []costhistory.Row {
		return []costhistory.Row{
			{Day: day, Kind: costhistory.Price, Namespace: onDemand, Name: "m5.large", Units: perHour * 24}, {Day: day, Kind: costhistory.Priced, Namespace: onDemand, Name: "m5.large", Units: 24},
			{Day: day, Kind: costhistory.Price, Namespace: "spot", Name: "c5.large", Units: perHour * 24}, {Day: day, Kind: costhistory.Priced, Namespace: "spot", Name: "c5.large", Units: 24},
		}
	}
	rows := append(beforeDay("2026-01-07", 24, map[string]float64{"web": 4, "old": 2, "same": 3}), beforeDay("2026-01-08", 24, map[string]float64{"web": 4, "old": 2, "same": 3})...)
	rows = append(rows, beforeDay("2026-01-09", 24, map[string]float64{"web": 6, "new": 1, "same": 3})...)
	rows = append(rows, beforeDay("2026-01-10", 12, map[string]float64{"web": 3, "new": 0.5, "same": 1.5})...) // half a day
	rows = append(rows, costhistory.Row{Day: "2026-01-09", Kind: costhistory.Balancers, Namespace: "shop", Name: "lb", Cost: 5, Units: 24})
	for day, perHour := range map[string]float64{"2026-01-07": 1, "2026-01-08": 1, "2026-01-09": 1.25} {
		rows = append(rows, price(day, perHour)...)
	}
	store := costhistory.NewMemStore(costhistory.Retention{Age: 100000 * time.Hour})
	if err := store.Add(now, rows); err != nil {
		t.Fatal(err)
	}
	s := &Server{config: &config.Config{}, costHistory: store}
	ask := func(days int, f spentFilter, share bool) *CostSpent {
		p := lastDays(now, days)
		r, _ := s.spentRows(p)
		if share {
			r = shareFree(r)
		}
		spent := s.spent(r, f, now, p)
		spent.FreeShared = share
		s.addBefore(spent, r, f, now, p, false)
		return spent
	}
	got := ask(2, spentFilter{}, false)
	b := got.Before
	// 36 hours against 48: three quarters of 18 is 13.5. The load balancer was
	// not recorded then, so 15 of the 20 compare.
	if b == nil || b.From != "2026-01-07" || b.To != "2026-01-08" || !near(b.Cost, 13.5) || !near(b.Now, 15) || len(b.LeftOut) != 1 {
		t.Fatalf("before = %+v", b)
	}
	if len(b.Gone) != 1 || b.Gone[0].Name != "old" || !near(b.Gone[0].Cost, 3) {
		t.Errorf("gone = %+v", b.Gone)
	}
	for _, r := range got.Rows {
		want := map[string]float64{"web": 6, "new": 0, "same": 4.5}
		if r.Name == "lb" {
			if r.Before != nil {
				t.Errorf("a load balancer that was not recorded then is compared: %v", *r.Before)
			}
		} else if r.Before == nil || !near(*r.Before, want[r.Name]) {
			t.Errorf("%s before = %v, want %v", r.Name, r.Before, want[r.Name])
		}
	}
	if len(b.Prices) != 1 || b.Prices[0].Type != "m5.large" {
		t.Errorf("prices = %+v, want the list price only", b.Prices)
	}
	text := spentText(got, "", "$", "/")
	wantAll(t, text, "That is $1.50 (11%) more than from 2026-01-07 to 2026-01-08, for the same number of hours.", "Compared without load balancers", "m5.large (+25%)", "What changed the most:\n- shop/web: +$3.00\n- shop/old: -$3.00\n- shop/new: +$1.50\n")

	if f, _ := newSpentFilter("shop", "^new$"); true {
		wantAll(t, spentText(ask(2, f, false), "new", "$", "/"), "It had no cost from 2026-01-07")
	}
	if ask(1, spentFilter{}, false).Before != nil {
		t.Error("today so far is not compared with a day")
	}
	if ask(3, spentFilter{}, false).Before != nil {
		t.Error("compared with days that were not recorded")
	}
	if ask(2, spentFilter{}, true).Before == nil {
		t.Error("free room shared by the same rule in both can be compared")
	}
	if err := store.Add(now, []costhistory.Row{{Day: "2026-01-09", Kind: costhistory.Room, Name: "general"}}); err != nil {
		t.Fatal(err)
	}
	if ask(2, spentFilter{}, true).Before != nil {
		t.Error("free room shared by another rule looks like a change")
	}
	if ask(2, spentFilter{}, false).Before == nil {
		t.Error("without sharing it that does not matter")
	}
}

func TestSpentPeriodBefore(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		days             int
		month, day, want string
	}{
		{7, "", "", "2026-02-25 2026-03-03"}, {7, "2026-03", "", "2026-02-01 2026-02-28"}, {7, "", "2026-03-01", "2026-02-28 2026-02-28"},
	} {
		p, err := newSpentPeriod(now, c.days, c.month, c.day)
		if err != nil {
			t.Fatal(err)
		}
		b := p.before(c.month != "")
		if got := strings.Join([]string{b.from.Format(costhistory.DayLayout), b.to.Format(costhistory.DayLayout)}, " "); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
