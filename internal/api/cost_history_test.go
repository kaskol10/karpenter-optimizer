package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestCostRows(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 73, costPod("shop", "web", 5, 50, nil))}, testStorage())
	now := time.Date(2026, 1, 10, 23, 45, 0, 0, time.FixedZone("CET", 3600))
	rows := costRows(r, now, 30*time.Minute)
	sum := 0.0
	seen := map[string]costhistory.Row{}
	for _, row := range rows {
		if row.Day != "2026-01-10" {
			t.Errorf("day = %s", row.Day)
		}
		sum += row.Cost
		seen[row.Kind+"/"+row.Namespace+"/"+row.Name] = row
	}
	if !near(sum, r.CostPerMonth/hoursPerMonth/2) {
		t.Errorf("rows add up to %v of %v", sum, r.CostPerMonth/hoursPerMonth/2)
	}
	if h := seen["hours//"]; h.Units != 0.5 || h.Cost != 0 {
		t.Errorf("hours = %+v", h)
	}
	if free := seen["free//general"]; !near(free.Cost, 0.025) || free.Units != 0.5 {
		t.Errorf("free = %+v", free)
	}
	if v := seen["volumes/shop/"]; v.Units != 1 {
		t.Errorf("volumes = %+v", v)
	}
}

// day is hours of a day with each thing's cost per month and units.
func historyDay(day string, hours float64, costs map[string][2]float64) []costhistory.Row {
	rows := []costhistory.Row{{Day: day, Kind: costhistory.Hours, Units: hours}}
	for name, v := range costs {
		rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Workload, Namespace: "shop", Name: name, Cost: v[0] / hoursPerMonth * hours, Units: v[1] * hours})
	}
	return rows
}

func TestBuildCostHistory(t *testing.T) {
	now := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	var rows []costhistory.Row
	rows = append(rows, historyDay("2026-01-05", 2, map[string][2]float64{"web": {900, 9}})...) // too short to count
	rows = append(rows, historyDay("2026-01-06", 24, map[string][2]float64{"web": {100, 2}, "old": {50, 1}, "same": {10, 1}})...)
	rows = append(rows, historyDay("2026-01-07", 24, map[string][2]float64{"web": {100, 2}, "old": {50, 1}, "same": {10, 1}})...)
	rows = append(rows, historyDay("2026-01-08", 24, map[string][2]float64{"web": {200, 4}, "new": {20, 1}, "same": {10.5, 1}})...)
	rows = append(rows, historyDay("2026-01-09", 12, map[string][2]float64{"web": {200, 4}, "new": {20, 1}, "same": {10.5, 1}})...)
	rows = append(rows, historyDay("2026-01-10", 9, map[string][2]float64{"web": {900, 9}})...) // not over
	h := buildCostHistory(rows, now)
	if len(h.Days) != 6 || !near(h.Days[4].CostPerMonth, 230.5) || h.Days[4].Hours != 12 {
		t.Fatalf("days = %+v", h.Days)
	}
	if h.Before == nil || h.Before.From != "2026-01-06" || h.Before.Days != 2 || h.After.To != "2026-01-09" ||
		!near(h.Before.CostPerMonth, 160) || !near(h.After.CostPerMonth, 230.5) {
		t.Fatalf("periods = %+v, %+v", h.Before, h.After)
	}
	if len(h.Moves) != 3 || h.Moves[0].Name != "web" || h.Moves[1].Name != "old" || h.Moves[2].Name != "new" {
		t.Fatalf("moves = %+v", h.Moves)
	}
	if web := h.Moves[0]; !near(web.Change, 100) || !near(web.UnitsBefore, 2) || !near(web.UnitsAfter, 4) {
		t.Errorf("web = %+v", web)
	}
	if h.Moves[1].After != 0 || h.Moves[2].Before != 0 || !near(h.OtherChange, 0.5) {
		t.Errorf("moves = %+v, other %v", h.Moves, h.OtherChange)
	}
	total := h.OtherChange
	for _, m := range h.Moves {
		total += m.Change
	}
	if !near(total, h.After.CostPerMonth-h.Before.CostPerMonth) {
		t.Errorf("the changes add up to %v", total)
	}
	if h := buildCostHistory(historyDay("2026-01-09", 24, map[string][2]float64{"web": {1, 1}}), now); h.Before != nil || len(h.Days) != 1 {
		t.Errorf("one day has nothing to compare: %+v", h)
	}
}

func TestSampleCostsSkipsIncomplete(t *testing.T) {
	s := mcpTestServer(t)
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	store := costhistory.NewMemStore(costhistory.DefaultRetention)
	s.costHistory = store
	if err := s.sampleCosts(context.Background(), time.Now().Add(-time.Hour)); err == nil { // no node has a price
		t.Error("does not say that prices are missing")
	}
	if rows, _ := store.Rows("2000-01-01", "2100-01-01"); len(rows) != 0 {
		t.Errorf("recorded %+v", rows)
	}
}

// A restart must not lose the time since the last sample.
func TestUncounted(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for name, c := range map[string]struct {
		last, started time.Time
		want          time.Duration
	}{
		"half an hour":         {ago(30 * time.Minute), ago(5 * time.Hour), 30 * time.Minute},
		"across a restart":     {ago(50 * time.Minute), ago(2 * time.Minute), 50 * time.Minute},
		"long gone":            {ago(9 * time.Hour), ago(2 * time.Minute), costSampleMax},
		"the first":            {time.Time{}, ago(20 * time.Minute), 20 * time.Minute},
		"a clock that is fast": {now.Add(time.Minute), ago(time.Hour), 0},
	} {
		if got := uncounted(c.last, c.started, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}

	s := &Server{costHistory: costhistory.NewMemStore(costhistory.DefaultRetention)}
	if got := s.firstCostSample(now); got != costSampleInterval {
		t.Errorf("first ever: %v", got)
	}
	for since, want := range map[time.Duration]time.Duration{10 * time.Minute: 20 * time.Minute, 3 * time.Hour: costSampleSoon} {
		s.costHistory = costhistory.NewMemStore(costhistory.DefaultRetention)
		if err := s.costHistory.Add(ago(since), nil); err != nil {
			t.Fatal(err)
		}
		if got := s.firstCostSample(now); got != want {
			t.Errorf("%v after the last sample: %v, want %v", since, got, want)
		}
	}
}

func TestSplitCostRows(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 730, costPod("shop", "web", 5, 50, nil))}, testStorage())
	midnight := time.Date(2030, 1, 10, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		now  time.Time
		want map[string]float64
	}{
		"within a day":    {midnight.Add(time.Hour), map[string]float64{"2030-01-10": 0.5}},
		"over midnight":   {midnight.Add(6 * time.Minute), map[string]float64{"2030-01-09": 0.4, "2030-01-10": 0.1}},
		"at midnight":     {midnight, map[string]float64{"2030-01-09": 0.5}},
		"a day in itself": {midnight.Add(30 * time.Minute), map[string]float64{"2030-01-10": 0.5}},
	} {
		hours, sum := map[string]float64{}, 0.0
		for _, row := range splitCostRows(r, c.now, 30*time.Minute) {
			sum += row.Cost
			if row.Kind == costhistory.Hours {
				hours[row.Day] += row.Units
			}
		}
		if len(hours) != len(c.want) || !near(sum, r.CostPerMonth/hoursPerMonth/2) {
			t.Errorf("%s: hours %v, cost %v", name, hours, sum)
		}
		for day, want := range c.want {
			if !near(hours[day], want) {
				t.Errorf("%s: hours %v, want %v", name, hours, c.want)
			}
		}
	}
}

func TestRetry(t *testing.T) {
	calls := 0
	failsTwice := func() error {
		if calls++; calls < 3 {
			return errors.New("not yet")
		}
		return nil
	}
	if err := retry(context.Background(), 6, time.Millisecond, failsTwice); err != nil || calls != 3 {
		t.Errorf("err %v after %d calls", err, calls)
	}
	calls = 0
	if err := retry(context.Background(), 2, time.Millisecond, failsTwice); err == nil || calls != 2 {
		t.Errorf("gives up with %v after %d calls", err, calls)
	}
	calls = 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := retry(ctx, 6, time.Hour, failsTwice); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Errorf("after the end: %v, %d calls", err, calls)
	}
}

func TestRecordedPeriod(t *testing.T) {
	day := func(d string, hours, perMonth float64) []costhistory.Row {
		return []costhistory.Row{
			{Day: d, Kind: costhistory.Hours, Units: hours},
			{Day: d, Kind: costhistory.Workload, Namespace: "shop", Name: "web", Cost: perMonth / hoursPerMonth * hours},
		}
	}
	if p := recordedPeriod(day("2030-01-01", 10, 100)); p != nil {
		t.Errorf("half a day says what a month costs: %+v", p)
	}
	rows := append(day("2030-01-01", 24, 100), day("2030-01-02", 24, 300)...)
	rows = append(rows, day("2030-01-03", 8, 9000)...)
	p := recordedPeriod(rows)
	if p == nil || p.Days != 2 || p.From != "2030-01-01" || p.To != "2030-01-02" || !near(p.CostPerMonth, 200) {
		t.Errorf("recorded = %+v", p)
	}
	free := costhistory.Row{Day: "2030-01-02", Kind: costhistory.Free, Name: "general", Cost: 400.0 / hoursPerMonth * 24}
	gpu := costhistory.Row{Day: "2030-01-02", Kind: costhistory.GPU, Name: costhistory.GPUMoney, Units: 99}
	if p := recordedPeriod(append(rows, free, gpu)); len(p.Holders) != 2 || p.Holders[0].Name != "general" || !near(p.Holders[0].CostPerMonth, 200) || p.Holders[1] != (CostHolder{Kind: "workload", Namespace: "shop", Name: "web", CostPerMonth: p.Holders[1].CostPerMonth}) || !near(p.Holders[1].CostPerMonth, 200) {
		t.Errorf("holders = %+v", p.Holders)
	}
}

func TestRecordedCostsLeavesTodayAndOldDaysOut(t *testing.T) {
	now := time.Date(2030, 1, 20, 23, 0, 0, 0, time.UTC)
	store := costhistory.NewMemStore(costhistory.DefaultRetention)
	for day, cost := range map[string]float64{"2030-01-12": 9000, "2030-01-13": 100, "2030-01-19": 300, "2030-01-20": 9000} {
		if err := store.Add(now, []costhistory.Row{{Day: day, Kind: costhistory.Hours, Units: 24}, {Day: day, Kind: costhistory.Free, Cost: cost / hoursPerMonth * 24}}); err != nil {
			t.Fatal(err)
		}
	}
	p := (&Server{costHistory: store}).recordedCosts(now)
	if p == nil || p.Days != 2 || !near(p.CostPerMonth, 200) {
		t.Errorf("recorded = %+v", p)
	}
	if p := (&Server{}).recordedCosts(now); p != nil {
		t.Errorf("without a history: %+v", p)
	}
}

func TestNewCostHistoryRetention(t *testing.T) {
	for _, c := range []struct {
		age, size string
		want      costhistory.Retention
	}{
		{"", "", costhistory.DefaultRetention},
		{"4d", "50GB", costhistory.Retention{Age: 4 * 24 * time.Hour, Bytes: 50 << 30}},
		{"soon", "50GB", costhistory.Retention{Age: costhistory.DefaultRetention.Age, Bytes: 50 << 30}},
	} {
		store, got, durable := newCostHistory(&config.Config{CostHistoryRetention: c.age, CostHistoryRetentionSize: c.size})
		if store == nil || got != c.want || durable {
			t.Errorf("%q, %q = %v, %v", c.age, c.size, got, durable)
		}
	}
}

// A kind that is recorded for some of the days counts at the rate of the days
// that have it whole, and is left out until there is one.
func TestRecordedPeriodLateKinds(t *testing.T) {
	period := func(from, last int) *CostPeriod { // load balancers from that day of the month on
		var rows []costhistory.Row
		for d := 1; d <= last; d++ {
			day := fmt.Sprintf("2030-01-%02d", d)
			rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Hours, Units: 24}, costhistory.Row{Day: day, Kind: costhistory.Free, Cost: 100.0 / hoursPerMonth * 24})
			if d >= from {
				cost := 50.0 / hoursPerMonth * 24
				if d == from && from > 1 {
					cost /= 4 // it started late that day
				}
				rows = append(rows, costhistory.Row{Day: day, Kind: costhistory.Balancers, Namespace: "gateway", Name: "public", Cost: cost, Units: 24})
			}
		}
		return recordedPeriod(rows)
	}
	for _, c := range []struct {
		from, last int
		want       float64
		left       string
	}{{1, 3, 150, ""}, {3, 3, 100, "2030-01-03"}, {3, 4, 150, ""}, {2, 7, 150, ""}, {9, 7, 100, ""}} {
		p := period(c.from, c.last)
		if !near(p.CostPerMonth, c.want) || p.LeftOut[costhistory.Balancers] != c.left {
			t.Errorf("from day %d of %d: %+v, want %v", c.from, c.last, p, c.want)
		}
		if text := leftOutText(p); (text != "") != (c.left != "") || !strings.Contains(text, c.left) {
			t.Errorf("text %q", text)
		}
	}
}
