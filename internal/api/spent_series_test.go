package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
)

func TestSpentSeries(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	rows := append(spentTestRows("2030-01-06"), spentTestRows("2030-01-07")...)
	rows = append(rows, spentTestRows("2029-12-31")...) // before the first day
	rows = append(rows, costhistory.Row{Day: "2030-01-07", Kind: costhistory.Unsplit, Cost: 9},
		costhistory.Row{Day: "2030-01-07", Kind: costhistory.Free, Name: "batch", Cost: 1})
	days := buildSpent(rows, spentFilter{}, now, lastDays(now, 7)).Days

	s := spentSeries(rows, spentFilter{}, days)
	if len(s.Free) != 7 || !near(s.Free[0], 0) || !near(s.Free[5], 4) || !near(s.Free[6], 5) {
		t.Errorf("free room of all pools: %v", s.Free)
	}
	if len(s.Namespaces) != 2 || s.Namespaces[0].Namespace != "shop" || !near(s.Namespaces[0].Days[6], 4.5) || !near(s.Namespaces[1].Days[5], 2) || s.Namespaces[0].Days[0] != 0 {
		t.Errorf("namespaces: %+v", s.Namespaces)
	}
	if len(s.Workloads) != 4 || s.Workloads[0].Name != "web" || s.Workloads[0].Kind != costhistory.Workload || !near(s.Workloads[0].Days[6], 3) || s.Workloads[3].Kind != costhistory.Volumes {
		t.Errorf("workloads: %+v", s.Workloads)
	}

	f, _ := newSpentFilter("shop", "^web")
	if s = spentSeries(rows, f, days); s.Free != nil || len(s.Namespaces) != 1 || len(s.Workloads) != 1 || !near(s.Namespaces[0].Days[6], 3) {
		t.Errorf("only what was asked for: %+v", s)
	}
	if s = spentSeries(rows, spentFilter{}, days[6:]); s != nil {
		t.Errorf("one day: %+v", s)
	}
	for i := range 9 {
		rows = append(rows, costhistory.Row{Day: "2030-01-06", Kind: costhistory.Workload, Namespace: fmt.Sprint("team-", i), Name: "app", Cost: 20 + float64(i)})
	}
	if s = spentSeries(rows, spentFilter{}, days); len(s.Namespaces) != spentSeriesMax || len(s.Workloads) != spentSeriesMax || s.Namespaces[0].Namespace != "team-8" {
		t.Errorf("only the dearest: %+v", s.Namespaces)
	}
}

func TestSpentDaysText(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	money := func(v float64) string { return moneyText("$", v) }
	rows := append(spentTestRows("2030-01-06"), spentTestRows("2030-01-07")...)
	// Dear on one day only, and not among the dearest of all days.
	rows = append(rows, costhistory.Row{Day: "2030-01-06", Kind: costhistory.Workload, Namespace: "load-test", Name: "run", Cost: 5})
	for i := range spentSeriesMax {
		for _, day := range []string{"2030-01-06", "2030-01-07"} {
			rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Workload, Namespace: fmt.Sprint("team-", i), Name: "app", Cost: 3})
		}
	}
	text := func(f spentFilter, period int) string {
		return spentDaysText(rows, f, buildSpent(rows, f, now, lastDays(now, period)).Days, "2030-01-07", money)
	}
	all := text(spentFilter{}, 7)
	t.Log(all)
	wantAll(t, all, "the last one first", "- 2030-01-07: $", " so far, ", "- 2030-01-06: $", "load-test $5.00, shop $4.50, free room on nodes $4.00, everything else $", "Nothing was recorded on 5 other days.")
	if strings.Index(all, "2030-01-07") > strings.Index(all, "2030-01-06") {
		t.Errorf("the last day is not first: %s", all)
	}
	f, _ := newSpentFilter("shop", "")
	wantAll(t, text(f, 7), "shop/web $3.00")
	f, _ = newSpentFilter("shop", "^web")
	if one := text(f, 7); strings.Contains(one, "shop/web") || !strings.Contains(one, "2030-01-06: $3.00") {
		t.Errorf("a single workload is named by the question already: %s", one)
	}
	gpu := costhistory.Row{Day: "2030-01-06", Kind: costhistory.Workload, Namespace: "models", Name: "chat", Cost: 200}
	rows = append(rows, gpu)
	if one := text(spentFilter{}, 7); !strings.Contains(one, "(models $200") {
		t.Errorf("nothing to tell apart in it: %s", one)
	}
	gpu.Name, gpu.Cost = "images", 90
	rows = append(rows, gpu)
	wantAll(t, text(spentFilter{}, 7), "models/chat $200, models/images $90, ")
	rows = rows[:len(rows)-2]
	if one := text(spentFilter{}, 1); one != "" {
		t.Errorf("one day: %s", one)
	}
	for i := range 40 {
		rows = append(rows, spentTestRows(now.AddDate(0, 0, -2-i).Format(costhistory.DayLayout))...)
	}
	if long := text(spentFilter{}, 42); strings.Count(long, "\n- ") != spentTextDays || !strings.Contains(long, "...and 11 days before them") {
		t.Errorf("only the last days: %s", long)
	}
}
