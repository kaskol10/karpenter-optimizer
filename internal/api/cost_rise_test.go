package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
)

func TestCostRise(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	// Eight to fourteen days ago, and the last seven, in money a day.
	rise := func(change func(*[]costhistory.Row), before, after map[string]float64) []AttentionItem {
		t.Helper()
		var rows []costhistory.Row
		for day := 1; day <= 15; day++ {
			costs, hours := before, 24.0
			if day >= 8 {
				costs = after
			}
			if day == 15 {
				costs, hours = map[string]float64{"shop/web": 1000}, 12 // today is not over, so it does not count
			}
			d := time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC).Format(costhistory.DayLayout)
			rows = append(rows, costhistory.Row{Day: d, Kind: costhistory.Hours, Units: hours})
			for name, cost := range costs {
				ns, name, _ := strings.Cut(name, "/")
				rows = append(rows, costhistory.Row{Day: d, Kind: costhistory.Workload, Namespace: ns, Name: name, Cost: cost, Units: hours})
			}
		}
		if change != nil {
			change(&rows)
		}
		store := costhistory.NewMemStore(costhistory.Retention{Age: 100000 * time.Hour})
		if err := store.Add(now, rows); err != nil {
			t.Fatal(err)
		}
		s := &Server{config: &config.Config{}, costHistory: store}
		return buildAttention(attentionInput{now: now, currency: "$", costRises: s.readCostRises(now)})
	}
	week := map[string]float64{"shop/web": 10, "shop/db": 10, "blog/web": 20, "ci/runner": 60}

	all := rise(nil, week, map[string]float64{"shop/web": 30, "shop/db": 10, "blog/web": 20, "ci/runner": 75})
	if len(all) != 1 || all[0].Title != "The cluster cost 35% more than the week before" || all[0].Path != "/cluster/spend?by=namespace" || !near(all[0].CostPerHour, 35.0/24) {
		t.Fatalf("cluster = %+v", all)
	}
	wantAll(t, strings.Join(all[0].Evidence, "\n"),
		"What went up the most: shop/web, +$140.\n$945 in the 7 days to 14 January, $700 for as many hours of the 7 before.\n",
		"shop: $280, $140 before.\n", "ci: $525, $420 before. Most of all ci/runner, +$105.")

	one := rise(nil, week, map[string]float64{"shop/web": 20, "shop/db": 10, "blog/web": 20, "ci/runner": 55})
	if len(one) != 1 || one[0].Title != "shop cost 50% more than the week before" || one[0].Path != "/cluster/spend?namespace=shop" || len(one[0].Evidence) != 2 {
		t.Fatalf("namespace = %+v", one)
	}
	added := rise(nil, week, map[string]float64{"shop/web": 10, "shop/db": 10, "blog/web": 20, "ci/runner": 60, "new/app": 10})
	if len(added) != 1 || added[0].Title != "new cost more than the week before" {
		t.Errorf("new namespace = %+v", added)
	}
	two := rise(nil, week, map[string]float64{"shop/web": 18, "shop/db": 10, "blog/web": 30, "ci/runner": 50})
	if len(two) != 1 || two[0].Title != "2 namespaces cost much more than the week before, blog the most" {
		t.Errorf("two = %+v", two)
	}

	up := map[string]float64{"shop/web": 30, "shop/db": 10, "blog/web": 20, "ci/runner": 75}
	quiet := map[string][]AttentionItem{
		"the same":     rise(nil, week, week),
		"less":         rise(nil, up, week),
		"another name": rise(nil, week, map[string]float64{"shop/api": 10, "shop/db": 10, "blog/web": 20, "ci/runner": 60}),
		"small money":  rise(nil, map[string]float64{"shop/web": 0.1}, map[string]float64{"shop/web": 0.2}),
		"small share":  rise(nil, map[string]float64{"shop/web": 1, "ci/runner": 99}, map[string]float64{"shop/web": 3, "ci/runner": 99}),
		"from Prometheus": rise(func(rows *[]costhistory.Row) {
			*rows = append(*rows, costhistory.Row{Day: "2026-01-02", Kind: costhistory.Filled, Units: 24})
		}, week, up),
		"not recorded": rise(func(rows *[]costhistory.Row) {
			kept := (*rows)[:0]
			for _, r := range *rows {
				if r.Day > "2026-01-02" {
					kept = append(kept, r)
				}
			}
			*rows = kept
		}, week, up),
	}
	for name, items := range quiet {
		if len(items) != 0 {
			t.Errorf("%s: %+v", name, items)
		}
	}
}
