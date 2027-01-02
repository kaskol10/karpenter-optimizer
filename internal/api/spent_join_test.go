package api

import (
	"regexp"
	"testing"

	"github.com/karpenter-optimizer/internal/costhistory"
)

func TestJoinMadeUp(t *testing.T) {
	row := func(day, kind, namespace, name string, cost, units float64) costhistory.Row {
		return costhistory.Row{Day: day, Kind: kind, Namespace: namespace, Name: name, Cost: cost, Units: units}
	}
	rows := []costhistory.Row{
		row("2030-01-01", costhistory.Hours, "", "", 0, 24),
		row("2030-01-01", costhistory.Workload, "ci", "runner", 1, 1),
		row("2030-01-01", costhistory.Workload, "ci", "runner-x2x4z", 2, 1),
		row("2030-01-01", costhistory.Held, "ci", "runner-x2x4z/spot", 0, 2),
		row("2030-01-01", costhistory.Held, "ci", "runner-b4c5d/spot", 0, 3),
		row("2030-01-01", costhistory.Used, "ci", "runner-x2x4z", 0, 0.5),
		row("2030-01-02", costhistory.Workload, "ci", "runner-b4c5d", 3, 1),
		row("2030-01-02", costhistory.Workload, "ci", "runner-zzbkv", 4, 1),
		row("2030-01-02", costhistory.Workload, "scan", "report-2bcd4fgh56", 1, 1),
		row("2030-01-02", costhistory.Workload, "scan", "report-7bcd8fgh92", 1, 1),
		row("2030-01-02", costhistory.Workload, "scan", "report-5bcd6fgh74", 1, 1),
		// Someone named these, or there are too few to tell.
		row("2030-01-02", costhistory.Workload, "shop", "app-https", 1, 1),
		row("2030-01-02", costhistory.Workload, "shop", "app-http2", 1, 1),
		row("2030-01-02", costhistory.Workload, "shop", "web-cache", 1, 1),
		// No digit in any of them.
		row("2030-01-02", costhistory.Workload, "words", "x-https", 1, 1),
		row("2030-01-02", costhistory.Workload, "words", "x-grpcs", 1, 1),
		row("2030-01-02", costhistory.Workload, "words", "x-rsync", 1, 1),
		// Not of the same namespace as the runners.
		row("2030-01-02", costhistory.Workload, "other", "runner-x2x4z", 1, 1),
	}
	got := map[costhistory.Row]bool{}
	total := 0.0
	for _, r := range joinMadeUp(rows) {
		got[r] = true
		total += r.Cost
	}
	for _, want := range []costhistory.Row{
		row("2030-01-01", costhistory.Workload, "ci", "runner", 3, 2),
		row("2030-01-01", costhistory.Held, "ci", "runner/spot", 0, 5),
		row("2030-01-01", costhistory.Used, "ci", "runner", 0, 0.5),
		row("2030-01-02", costhistory.Workload, "ci", "runner", 7, 2),
		row("2030-01-02", costhistory.Workload, "scan", "report", 3, 3),
		row("2030-01-02", costhistory.Workload, "shop", "app-https", 1, 1),
		row("2030-01-02", costhistory.Workload, "words", "x-rsync", 1, 1),
		row("2030-01-02", costhistory.Workload, "other", "runner-x2x4z", 1, 1),
		rows[0],
	} {
		if !got[want] {
			t.Errorf("missing %+v", want)
		}
	}
	if len(got) != 13 || !near(total, 20) {
		t.Errorf("%d rows, %v in all: %+v", len(got), total, got)
	}

	// The full name of one still finds them.
	f := spentFilter{find: regexp.MustCompile("report-2bcd4fgh56")}
	if _, of := f.forPod(joinMadeUp(rows), "report-2bcd4fgh56"); of != "scan/report" {
		t.Errorf("found %q", of)
	}
}
