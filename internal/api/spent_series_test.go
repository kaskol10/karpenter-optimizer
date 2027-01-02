package api

import (
	"fmt"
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
