package footprint

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuild(t *testing.T) {
	rows := []Row{
		{Day: "2026-03-02", SKU: "/instance/gpu-large/zone-1", Category: "instances", KgCO2e: 1.5, M3Water: 0.002},
		{Day: "2026-03-01", SKU: "/instance/gpu-large/zone-1", Category: "instances", KgCO2e: 1.0, M3Water: 0.001},
		{Day: "2026-03-01", SKU: "/storage/block/zone-1", Category: "block_storage", KgCO2e: 4.0},
		{Day: "2026-03-01", SKU: "/instance/small/zone-1", Category: "instances", KgCO2e: 0.25},
	}
	r := Build(rows)
	if r.Totals.KgCO2e != 6.75 || r.Totals.M3Water != 0.003 {
		t.Fatalf("totals = %+v", r.Totals)
	}
	if len(r.ByDay) != 2 || r.ByDay[0].Day != "2026-03-01" || r.ByDay[0].KgCO2e != 5.25 || r.ByDay[1].KgCO2e != 1.5 {
		t.Fatalf("byDay = %+v", r.ByDay)
	}
	if len(r.ByCategory) != 2 || r.ByCategory[0].Name != "block_storage" || r.ByCategory[1].KgCO2e != 2.75 {
		t.Fatalf("byCategory = %+v", r.ByCategory)
	}
	if len(r.BySKU) != 3 || r.BySKU[1].Name != "/instance/gpu-large/zone-1" || r.BySKU[1].Category != "instances" || r.BySKU[1].KgCO2e != 2.5 {
		t.Fatalf("bySku = %+v", r.BySKU)
	}
	if empty := Build(nil); empty.ByDay == nil || empty.ByCategory == nil || empty.BySKU == nil {
		t.Fatal("an empty report must hold empty slices, not nil")
	}
}

func TestMemStore(t *testing.T) {
	m := NewMemStore(10 * 24 * time.Hour)
	m.now = func() time.Time { return time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC) }
	if first, last, _ := m.Bounds(); first != "" || last != "" {
		t.Fatalf("empty bounds = %q %q", first, last)
	}
	_ = m.ReplaceDay("2026-03-18", []Row{{Day: "2026-03-18", SKU: "a", KgCO2e: 1}})
	_ = m.ReplaceDay("2026-03-17", []Row{{Day: "2026-03-17", SKU: "a", KgCO2e: 2}, {Day: "2026-03-17", SKU: "b", KgCO2e: 3}})
	// A revised day replaces the earlier figures.
	_ = m.ReplaceDay("2026-03-17", []Row{{Day: "2026-03-17", SKU: "a", KgCO2e: 5}})
	// A day past retention goes at the next write.
	_ = m.ReplaceDay("2026-03-01", []Row{{Day: "2026-03-01", SKU: "a", KgCO2e: 9}})
	rows, _ := m.Rows("2026-03-01", "2026-03-31")
	if len(rows) != 2 || rows[0].Day != "2026-03-17" || rows[0].KgCO2e != 5 || rows[1].Day != "2026-03-18" {
		t.Fatalf("rows = %+v", rows)
	}
	if first, last, _ := m.Bounds(); first != "2026-03-17" || last != "2026-03-18" {
		t.Fatalf("bounds = %q %q", first, last)
	}
	if rows, _ := m.Rows("2026-03-18", "2026-03-18"); len(rows) != 1 {
		t.Fatalf("one day = %+v", rows)
	}
}

const scalewayDay = `{
  "start_date": "2026-03-17T00:00:00Z", "end_date": "2026-03-18T00:00:00Z",
  "total_impact": {"kg_co2_equivalent": 3.5, "m3_water_usage": 0.004},
  "projects": [{
    "project_id": "11111111-1111-1111-1111-111111111111",
    "total_project_impact": {"kg_co2_equivalent": 3.5, "m3_water_usage": 0.004},
    "regions": [{
      "region": "fr-par",
      "skus": [{"sku": "/k8s/control-plane/fr-par", "total_sku_impact": {"kg_co2_equivalent": 0.5, "m3_water_usage": 0}, "service_category": "containers", "product_category": "kubernetes"}],
      "zones": [{
        "zone": "fr-par-2",
        "skus": [
          {"sku": "/instance/server/gpu_large/fr-par-2", "total_sku_impact": {"kg_co2_equivalent": 2, "m3_water_usage": 0.003}, "service_category": "compute", "product_category": "instances"},
          {"sku": "/storage/block/volume/fr-par-2", "total_sku_impact": {"kg_co2_equivalent": 1, "m3_water_usage": 0.001}, "service_category": "storage", "product_category": "block_storage"}
        ]
      }]
    }]
  }]
}`

func TestScalewayDay(t *testing.T) {
	var got *http.Request
	body := scalewayDay
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	s := &Scaleway{BaseURL: srv.URL, SecretKey: "secret", OrganizationID: "org", ProjectIDs: []string{"p1", "p2"}}
	day := time.Date(2026, 3, 17, 15, 4, 0, 0, time.UTC)

	rows, ok, err := s.Day(context.Background(), day)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	q := got.URL.Query()
	if got.URL.Path != "/environmental-footprint/v1alpha1/data/query" || got.Header.Get("X-Auth-Token") != "secret" ||
		q.Get("organization_id") != "org" || q.Get("start_date") != "2026-03-17T00:00:00Z" || q.Get("end_date") != "2026-03-18T00:00:00Z" ||
		strings.Join(q["project_ids"], ",") != "p1,p2" {
		t.Fatalf("request = %s (token %q)", got.URL, got.Header.Get("X-Auth-Token"))
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	want := Row{Day: "2026-03-17", Project: "11111111-1111-1111-1111-111111111111", Locality: "fr-par", SKU: "/k8s/control-plane/fr-par", Category: "kubernetes", KgCO2e: 0.5}
	if rows[0] != want {
		t.Fatalf("region row = %+v", rows[0])
	}
	if rows[1].Locality != "fr-par-2" || rows[1].Category != "instances" || rows[1].KgCO2e != 2 || rows[1].M3Water != 0.003 {
		t.Fatalf("zone row = %+v", rows[1])
	}

	// A day not published yet has no projects: nothing to store.
	body = `{"start_date":"2026-03-17T00:00:00Z","end_date":"2026-03-18T00:00:00Z","total_impact":null,"projects":null}`
	if rows, ok, err := s.Day(context.Background(), day); err != nil || ok || rows != nil {
		t.Fatalf("unpublished day: rows=%v ok=%v err=%v", rows, ok, err)
	}

	status, body = http.StatusForbidden, `{"message":"insufficient permissions"}`
	if _, _, err := s.Day(context.Background(), day); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("forbidden: %v", err)
	}

	// A request that cannot be sent must not quote the URL: it names the
	// organization.
	srv.Close()
	if _, _, err := s.Day(context.Background(), day); err == nil || strings.Contains(err.Error(), "organization_id") {
		t.Fatalf("unreachable: %v", err)
	}
}

type fakeProvider struct {
	asked []string
	// published is the last day the provider has; failOn fails that day.
	published string
	failOn    string
}

func (f *fakeProvider) Name() string { return "fake" }

func (f *fakeProvider) InstanceSKU(string, string) string { return "" }

func (f *fakeProvider) Day(_ context.Context, day time.Time) ([]Row, bool, error) {
	d := day.Format(DayLayout)
	f.asked = append(f.asked, d)
	if d == f.failOn {
		return nil, false, errors.New("boom")
	}
	if d > f.published {
		return nil, false, nil
	}
	return []Row{{Day: d, SKU: "a", KgCO2e: 1}}, true, nil
}

func TestCollector(t *testing.T) {
	now := time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC)
	store := NewMemStore(0)
	store.now = func() time.Time { return now }
	p := &fakeProvider{published: "2026-03-18"}
	c := &Collector{Provider: p, Store: store, BackfillDays: 5, Now: func() time.Time { return now }}

	// Empty store: the backfill, up to yesterday. The 19th is not published.
	n, err := c.Collect(context.Background())
	if err != nil || n != 4 {
		t.Fatalf("first collect n=%d err=%v", n, err)
	}
	if got := strings.Join(p.asked, ","); got != "2026-03-15,2026-03-16,2026-03-17,2026-03-18,2026-03-19" {
		t.Fatalf("first collect asked %s", got)
	}
	if first, last, _ := store.Bounds(); first != "2026-03-15" || last != "2026-03-18" {
		t.Fatalf("bounds = %q %q", first, last)
	}

	// Later: the last week is read again (revisions) plus the new days.
	now = time.Date(2026, 4, 2, 9, 0, 0, 0, time.UTC)
	p.asked, p.published = nil, "2026-04-01"
	if _, err := c.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.asked[0] != "2026-03-28" || p.asked[len(p.asked)-1] != "2026-04-01" {
		t.Fatalf("second collect asked %v", p.asked)
	}

	// An error stops the pass; the days before it are kept.
	now = time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	p.asked, p.published, p.failOn = nil, "2026-04-04", "2026-04-03"
	if _, err := c.Collect(context.Background()); err == nil {
		t.Fatal("expected the provider error")
	}
	if _, last, _ := store.Bounds(); last != "2026-04-02" {
		t.Fatalf("last day after an error = %q", last)
	}
}
