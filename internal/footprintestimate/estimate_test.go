package footprintestimate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/gatewaydash"
)

var testDay = time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)

func f(v float64) *float64 { return &v }

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

type stubNodes struct {
	nodes []NodeDay
	ok    bool
}

func (s stubNodes) Day(context.Context, time.Time) ([]NodeDay, bool, error) {
	return s.nodes, s.ok, nil
}

// stubHardware: 1 W per percent of CPU load over 10 W, plus 200 W of GPU on
// g-types.
type stubHardware struct{ err error }

func (s stubHardware) Profile(_ context.Context, it string, load int) (Profile, bool, error) {
	switch {
	case s.err != nil:
		return Profile{}, false, s.err
	case it == "zz.large":
		return Profile{}, false, nil
	case it[0] == 'g':
		return Profile{KgPerHour: 0.01, Watts: 210 + float64(load), GPUWatts: 200}, true, nil
	}
	return Profile{KgPerHour: 0.001, Watts: 10 + float64(load)}, true, nil
}

type stubGrid struct{ days map[string]float64 }

func (s stubGrid) Day(_ context.Context, country string, _ time.Time) (float64, bool, error) {
	v, ok := s.days[country]
	return v, ok, nil
}

func TestEstimatorDay(t *testing.T) {
	e := &Estimator{Hardware: stubHardware{}, Grid: stubGrid{map[string]float64{"ie": 0.2}}, Nodes: stubNodes{ok: true, nodes: []NodeDay{
		{Name: "a", InstanceType: "m5.large", Region: "eu-west-1", Hours: 24, CPULoad: f(0.30)},
		{Name: "b", InstanceType: "m5.large", Region: "eu-west-1", Hours: 6}, // load unknown: 50%
		{Name: "c", InstanceType: "g5.xlarge", Region: "eu-west-1", Hours: 10, CPULoad: f(0), GPUWatts: f(80)},
		{Name: "d", InstanceType: "zz.large", Region: "eu-west-1", Hours: 5},
		{Name: "e", InstanceType: "m5.large", Region: "us-east-1", Hours: 7},
		{Name: "f", Hours: 3},
		{Name: "g", InstanceType: "OTHER-2C", Region: "fr-par", Hours: 24}, // another cloud
	}}}
	rows, ok, err := e.Day(context.Background(), testDay)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	r := Build(rows)
	// m5: 24h at 40 W + 6h at 60 W = 1.32 kWh; g5: 10h at 210-200+80 = 90 W.
	near(t, "kWh", r.Totals.KWh, 1.32+0.9)
	near(t, "manufacturing", r.Totals.KgManufacturing, 30*0.001+10*0.01)
	near(t, "electricity", r.Totals.KgElectricity, 2.22*1.10*0.2)
	near(t, "total", r.Totals.KgCO2e, r.Totals.KgManufacturing+r.Totals.KgElectricity)
	near(t, "node hours", r.Totals.NodeHours, 40)
	near(t, "measured GPU", r.MeasuredGPUHours, 10)
	near(t, "assumed load", r.AssumedLoadHours, 6)
	if len(r.Regions) != 1 || r.Regions[0].PUE != 1.10 {
		t.Fatalf("regions = %+v", r.Regions)
	}
	near(t, "grid", r.Regions[0].GramsPerKWh, 200)

	want := []Gap{
		{InstanceType: "m5.large", Region: "us-east-1", Reason: ReasonNoGrid, NodeHours: 7},
		{InstanceType: "zz.large", Region: "eu-west-1", Reason: ReasonNoProfile, NodeHours: 5},
		{Reason: ReasonNoType, NodeHours: 3},
	}
	if fmt.Sprint(r.NotEstimated) != fmt.Sprint(want) {
		t.Errorf("notEstimated = %+v", r.NotEstimated)
	}
}

func TestEstimatorDayWaitsForItsInputs(t *testing.T) {
	nodes := []NodeDay{{Name: "a", InstanceType: "m5.large", Region: "eu-west-1", Hours: 24}}
	for name, e := range map[string]*Estimator{
		"nodes": {Hardware: stubHardware{}, Grid: stubGrid{map[string]float64{"ie": 1}}, Nodes: stubNodes{}},
		"grid":  {Hardware: stubHardware{}, Grid: stubGrid{}, Nodes: stubNodes{nodes, true}, Now: func() time.Time { return testDay.AddDate(0, 0, 3) }},
	} {
		if _, ok, err := e.Day(context.Background(), testDay); ok || err != nil {
			t.Errorf("%s missing: ok=%v err=%v", name, ok, err)
		}
	}
	e := &Estimator{Hardware: stubHardware{errors.New("down")}, Grid: stubGrid{}, Nodes: stubNodes{nodes, true}}
	if _, ok, err := e.Day(context.Background(), testDay); ok || err == nil {
		t.Errorf("hardware down: ok=%v err=%v", ok, err)
	}
}

// A grid with a hole must not take the other regions' day with it.
func TestEstimatorDayWithAGridGap(t *testing.T) {
	e := &Estimator{Hardware: stubHardware{}, Grid: stubGrid{map[string]float64{"de": 0.4}},
		Now: func() time.Time { return testDay.AddDate(0, 0, 4) },
		Nodes: stubNodes{ok: true, nodes: []NodeDay{
			{Name: "a", InstanceType: "m5.large", Region: "eu-west-1", Hours: 24},
			{Name: "b", InstanceType: "m5.large", Region: "eu-west-1", Hours: 24},
			{Name: "c", InstanceType: "m5.large", Region: "eu-central-1", Hours: 12},
		}}}
	rows, ok, err := e.Day(context.Background(), testDay)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	r := Build(rows)
	near(t, "node hours", r.Totals.NodeHours, 12)
	want := []Gap{{InstanceType: "m5.large", Region: "eu-west-1", Reason: ReasonGridGap, NodeHours: 48}}
	if fmt.Sprint(r.NotEstimated) != fmt.Sprint(want) {
		t.Errorf("notEstimated = %+v", r.NotEstimated)
	}
}

func TestEveryRegionHasAnOverhead(t *testing.T) {
	for name, r := range awsRegions {
		if r.PUE < 1 || r.PUE > 2 {
			t.Errorf("%s: PUE %v", name, r.PUE)
		}
	}
}

func TestBoavizta(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Provider string `json:"provider"`
			Type     string `json:"instance_type"`
			Usage    struct {
				Load int `json:"time_workload"`
			} `json:"usage"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Provider != "aws" || body.Usage.Load != 20 {
			t.Errorf("body = %+v err %v", body, err)
		}
		switch body.Type {
		case "g5.12xlarge":
			_, _ = fmt.Fprint(w, `{"impacts":{"gwp":{"embedded":{"value":18.0}}},"verbose":{"avg_power":{"value":878.8},"hours_life_time":{"value":52560.0},"gpu_units":{"value":4.0},"GPU-1":{"avg_power":{"value":205.5},"units":{"value":8.0}}}}`)
		case "zz.large":
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"detail":"zz.large at aws not found"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"detail":"Not Found"}`)
		}
	}))
	defer srv.Close()
	b := &Boavizta{URL: srv.URL + "/", LifetimeYears: 4}
	for range 2 { // the second answer is cached
		p, ok, err := b.Profile(context.Background(), "g5.12xlarge", 20)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		// 6 years in the answer, 4 asked for.
		near(t, "KgPerHour", p.KgPerHour, 0.018*6/4)
		near(t, "Watts", p.Watts, 878.8)
		near(t, "GPUWatts", p.GPUWatts, 822) // the instance's 4 cards, not the server's 8
	}
	if calls != 1 {
		t.Errorf("calls = %d", calls)
	}
	if _, ok, err := b.Profile(context.Background(), "zz.large", 20); ok || err != nil {
		t.Errorf("unknown type: ok=%v err=%v", ok, err)
	}
	if _, _, err := b.Profile(context.Background(), "m5.large", 20); err == nil {
		t.Error("a 404 that is not about the type must be an error")
	}
}

func TestEnergyCharts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v2/public_power" || r.URL.Query().Get("country") != "ie" {
			t.Errorf("asked %s", r.URL)
		}
		start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
		end, _ := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
		type slot struct {
			Timestamp string              `json:"timestamp"`
			Values    map[string]*float64 `json:"values"`
		}
		var data []slot
		for x := start; x <= end; x += 1800 {
			at := time.Unix(x, 0).UTC()
			v := map[string]*float64{
				"fossil_gas": f(100), "wind_onshore": f(300), "others": f(20),
				// None of these is electricity being generated.
				"load": f(900), "cross_border_electricity_trading": f(500), "hydro_pumped_storage": f(50),
				"hydro_pumped_storage_consumption": f(-60), "battery": f(5), "renewable_share_of_load": f(75), "nuclear": nil,
			}
			switch {
			case at.Day() == 11:
				v["others"] = f(200) // a third of it has no factor
			case at.Day() == 12 && at.Hour() >= 10:
				v = map[string]*float64{"fossil_gas": nil} // not published
			}
			// A local offset, as the API sends it.
			data = append(data, slot{at.In(time.FixedZone("", 3600)).Format(time.RFC3339), v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	e := &EnergyCharts{URL: srv.URL, Now: func() time.Time { return testDay.AddDate(0, 0, 5) }}
	want := (100*490.0 + 300*11.0) / 400 / 1000
	for _, ahead := range []int{0, 3} {
		v, ok, err := e.Day(context.Background(), "ie", testDay.AddDate(0, 0, ahead))
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		near(t, "kg/kWh", v, want)
	}
	for name, ahead := range map[string]int{"mostly unknown sources": 1, "partial": 2} {
		if _, ok, err := e.Day(context.Background(), "ie", testDay.AddDate(0, 0, ahead)); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", name, ok, err)
		}
	}
	if calls != 1 {
		t.Errorf("calls = %d, want one for the whole range", calls)
	}
}

type stubProm struct {
	at      map[string]time.Time
	results map[string][]gatewaydash.Sample
}

func (s *stubProm) Query(_ context.Context, q string, at time.Time) ([]gatewaydash.Sample, error) {
	s.at[q] = at
	return s.results[q], nil
}

func sample(v float64, kv ...string) gatewaydash.Sample {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return gatewaydash.Sample{Metric: m, Value: v}
}

func TestPrometheusNodes(t *testing.T) {
	const typ, reg = "label_node_kubernetes_io_instance_type", "label_topology_kubernetes_io_region"
	p := &stubProm{at: map[string]time.Time{}, results: map[string][]gatewaydash.Sample{
		startQuery: {sample(3)},
		hoursQuery: {sample(24.1, "node", "n1"), sample(6, "node", "n2"), sample(2, "node", "n3"), sample(1, "node", "gone")},
		typesQuery: {sample(1, "node", "n1", typ, "g5.xlarge", reg, "eu-west-1"), sample(1, "node", "n2", typ, "m5.large", reg, "eu-west-1")},
		// n2 got n1's address after it left.
		namesQuery:    {sample(1, "instance", "10.0.0.1:9100", "pod", "e1", "nodename", "n1"), sample(1, "instance", "10.0.0.1:9100", "pod", "e2", "nodename", "n2")},
		idleQuery:     {sample(80, "instance", "10.0.0.1:9100", "pod", "e1"), sample(10, "instance", "10.0.0.1:9100", "pod", "e2")},
		cpuQuery:      {sample(100, "instance", "10.0.0.1:9100", "pod", "e1"), sample(20, "instance", "10.0.0.1:9100", "pod", "e2")},
		gpuQuery:      {sample(90, "Hostname", "n1"), sample(70, "Hostname", "n2")},
		gpuHoursQuery: {sample(20, "Hostname", "n1"), sample(1, "Hostname", "n2")},
	}}
	src := &PrometheusNodes{Prometheus: p, Live: func(context.Context) (map[string]NodeType, error) {
		return map[string]NodeType{"n3": {"c5.large", "eu-west-1"}, "n1": {"old", "old"}}, nil
	}}
	nodes, ok, err := src.Day(context.Background(), testDay)
	if err != nil || !ok || len(nodes) != 4 {
		t.Fatalf("nodes=%+v ok=%v err=%v", nodes, ok, err)
	}
	if !p.at[startQuery].Equal(testDay.Add(time.Hour)) || !p.at[hoursQuery].Equal(testDay.Add(24*time.Hour)) {
		t.Errorf("evaluated at %v", p.at)
	}
	n1, n2, n3, gone := nodes[0], nodes[1], nodes[2], nodes[3]
	if n1.InstanceType != "g5.xlarge" || n1.Hours != 24 || n1.GPUWatts == nil || *n1.GPUWatts != 90 {
		t.Errorf("n1 = %+v", n1)
	}
	near(t, "n1 load", *n1.CPULoad, 0.2)
	near(t, "n2 load", *n2.CPULoad, 0.5)
	if n2.GPUWatts != nil {
		t.Error("an hour of GPU power must not stand for six")
	}
	if n3.InstanceType != "c5.large" || n3.CPULoad != nil {
		t.Errorf("n3 = %+v", n3)
	}
	if gone.InstanceType != "" {
		t.Errorf("gone = %+v", gone)
	}

	p.results[startQuery] = nil
	if _, ok, err := src.Day(context.Background(), testDay); ok || err != nil {
		t.Errorf("a day whose start is gone: ok=%v err=%v", ok, err)
	}
}

func TestCollector(t *testing.T) {
	store := NewMemStore(0)
	store.now = func() time.Time { return testDay }
	c := &Collector{
		Estimator: &Estimator{Hardware: stubHardware{}, Grid: stubGrid{map[string]float64{"ie": 0.2}},
			Nodes: stubNodes{ok: true, nodes: []NodeDay{{Name: "a", InstanceType: "m5.large", Region: "eu-west-1", Hours: 24}}}},
		Store: store, BackfillDays: 10, Now: func() time.Time { return testDay.Add(5 * time.Hour) },
	}
	if n, err := c.Collect(context.Background()); n != 10 || err != nil {
		t.Fatalf("first pass: %d %v", n, err)
	}
	if first, last, _ := store.Bounds(); first != "2026-02-28" || last != "2026-03-09" {
		t.Fatalf("bounds %s..%s", first, last)
	}
	// The next pass reads the last week again; a day that can no longer be
	// estimated keeps what it had.
	c.Estimator.Nodes = stubNodes{}
	if n, err := c.Collect(context.Background()); n != 0 || err != nil {
		t.Fatalf("second pass: %d %v", n, err)
	}
	if rows, _ := store.Rows("2026-03-09", "2026-03-09"); len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}

// countingNodes says how often a day was read.
type countingNodes struct {
	stubNodes
	reads int
}

func (c *countingNodes) Day(ctx context.Context, day time.Time) ([]NodeDay, bool, error) {
	c.reads++
	return c.stubNodes.Day(ctx, day)
}

func TestProvisionalDays(t *testing.T) {
	store := NewMemStore(0)
	store.now = func() time.Time { return testDay }
	nodes := &countingNodes{stubNodes: stubNodes{ok: true, nodes: []NodeDay{{Name: "a", InstanceType: "m5.large", Region: "eu-west-1", Hours: 10, CPULoad: f(0.9)}}}}
	c := &Collector{
		Estimator: &Estimator{Hardware: stubHardware{}, Grid: stubGrid{}, Nodes: nodes},
		Store:     store, Now: func() time.Time { return testDay.Add(5 * time.Hour) },
	}
	if rows, err := c.Provisional(context.Background()); len(rows) != 0 || err != nil {
		t.Fatalf("nothing to average yet: %+v %v", rows, err)
	}
	day := func(day string, grid float64) {
		row := Row{Day: day, InstanceType: "m5.large", Region: "eu-west-1", GridKgPerKWh: grid}
		other := Row{Day: day, InstanceType: "m5.xlarge", Region: "eu-west-1", GridKgPerKWh: grid}
		if err := store.ReplaceDay(day, []Row{row, other, {Day: day, Region: "us-east-1", Reason: ReasonNoGrid}}); err != nil {
			t.Fatal(err)
		}
	}
	day("2026-02-20", 9) // more than a week before the last one
	day("2026-03-06", 0.1)
	day("2026-03-07", 0.3)
	rows, err := c.Provisional(context.Background())
	if err != nil || len(rows) != 2 || rows[0].Day != "2026-03-08" || rows[1].Day != "2026-03-09" || !rows[0].Provisional {
		t.Fatalf("rows = %+v err=%v", rows, err)
	}
	near(t, "electricity", rows[0].KgElectricity, 1*1.10*0.2) // 10 h at 100 W
	if _, last, _ := store.Bounds(); last != "2026-03-07" {
		t.Errorf("a provisional day was stored: %s", last)
	}
	r := Build(append([]Row{{Day: "2026-03-07", Region: "eu-west-1"}}, rows...))
	if len(r.ByDay) != 3 || r.ByDay[0].Provisional || !r.ByDay[1].Provisional {
		t.Errorf("byDay = %+v", r.ByDay)
	}
	// Asked again, the days are not read again, until the grid is another.
	if _, err := c.Provisional(context.Background()); err != nil || nodes.reads != 2 {
		t.Errorf("%d reads, err=%v", nodes.reads, err)
	}
	day("2026-03-08", 0.5)
	rows, _ = c.Provisional(context.Background())
	if len(rows) != 1 || nodes.reads != 3 {
		t.Fatalf("rows = %+v after %d reads", rows, nodes.reads)
	}
	near(t, "new average", rows[0].GridKgPerKWh, 0.3)
}

// TestPostgresStore runs when FOOTPRINT_TEST_DSN is set (see
// internal/footprint/postgres_test.go).
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("FOOTPRINT_TEST_DSN")
	if dsn == "" {
		t.Skip("FOOTPRINT_TEST_DSN not set")
	}
	p, err := NewPostgres(context.Background(), dsn, 10*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	p.now = func() time.Time { return testDay }
	if _, err := p.pool.Exec(context.Background(), `TRUNCATE footprint_estimate_daily`); err != nil {
		t.Fatal(err)
	}
	if first, last, err := p.Bounds(); first != "" || last != "" || err != nil {
		t.Fatal(first, last, err)
	}
	row := Row{Day: "2026-03-09", InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 1, KgManufacturing: 2, KgElectricity: 3,
		KWh: 4, PUE: 1.1, GridKgPerKWh: 0.2, MeasuredGPUHours: 5, AssumedLoadHours: 6}
	gap := Row{Day: "2026-03-09", InstanceType: "zz.large", Region: "eu-west-1", NodeHours: 7, Reason: ReasonNoProfile}
	for _, d := range []string{"2026-02-01", "2026-03-09", "2026-03-09"} { // expired, stored, replaced
		if err := p.ReplaceDay(d, []Row{row, gap}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := p.Rows("2026-01-01", "2026-03-31")
	if err != nil || len(rows) != 2 || rows[0] != row || rows[1] != gap {
		t.Fatalf("rows = %+v err=%v", rows, err)
	}
	if first, last, err := p.Bounds(); first != "2026-03-09" || last != first || err != nil {
		t.Fatal(first, last, err)
	}
}
