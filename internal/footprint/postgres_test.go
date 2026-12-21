package footprint

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPostgresStore runs against a real database when FOOTPRINT_TEST_DSN is
// set, for example:
//
//	docker run --rm -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	FOOTPRINT_TEST_DSN=postgres://postgres:pw@localhost:55432/postgres go test ./internal/footprint/
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("FOOTPRINT_TEST_DSN")
	if dsn == "" {
		t.Skip("FOOTPRINT_TEST_DSN not set")
	}
	ctx := context.Background()
	p, err := NewPostgres(ctx, dsn, 10*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	if _, err := p.pool.Exec(ctx, `TRUNCATE footprint_daily, footprint_gpu_share_daily`); err != nil {
		t.Fatal(err)
	}
	p.now = func() time.Time { return time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC) }
	if first, last, err := p.Bounds(); err != nil || first != "" || last != "" {
		t.Fatalf("empty bounds = %q %q, %v", first, last, err)
	}
	row := func(day, sku string, kg float64) Row {
		return Row{Day: day, Project: "p", Locality: "zone-1", SKU: sku, Category: "instances", KgCO2e: kg, M3Water: kg / 1000}
	}
	if err := p.ReplaceDay("2026-03-17", []Row{row("2026-03-17", "a", 2), row("2026-03-17", "b", 3)}); err != nil {
		t.Fatal(err)
	}
	// A revised day replaces the earlier figures; a repeated key adds up.
	if err := p.ReplaceDay("2026-03-17", []Row{row("2026-03-17", "a", 5), row("2026-03-17", "a", 1)}); err != nil {
		t.Fatal(err)
	}
	if err := p.ReplaceDay("2026-03-18", []Row{row("2026-03-18", "a", 1)}); err != nil {
		t.Fatal(err)
	}
	// A day past retention is purged by the next write.
	if err := p.ReplaceDay("2026-03-01", []Row{row("2026-03-01", "a", 9)}); err != nil {
		t.Fatal(err)
	}
	rows, err := p.Rows("2026-03-01", "2026-03-31")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Day != "2026-03-17" || rows[0].KgCO2e != 6 || rows[0].Category != "instances" || rows[1].Day != "2026-03-18" {
		t.Fatalf("rows = %+v", rows)
	}
	if first, last, err := p.Bounds(); err != nil || first != "2026-03-17" || last != "2026-03-18" {
		t.Fatalf("bounds = %q %q, %v", first, last, err)
	}

	// GPU time accumulates per day and key.
	k := ShareKey{InstanceType: "GPU-LARGE-2", Zone: "zone-2", Model: "chat"}
	if rows, first, err := p.Shares("2026-03-01", "2026-03-31"); err != nil || rows != nil || first != "" {
		t.Fatalf("empty shares = %v %q %v", rows, first, err)
	}
	if err := p.AddShares([]ShareRow{{Day: "2026-03-18", ShareKey: k, Seconds: 60}, {Day: "2026-03-18", ShareKey: ShareKey{InstanceType: "GPU-LARGE-2", Zone: "zone-2"}, Seconds: 120}}); err != nil {
		t.Fatal(err)
	}
	if err := p.AddShares([]ShareRow{{Day: "2026-03-18", ShareKey: k, Seconds: 30}, {Day: "2026-03-19", ShareKey: k, Seconds: 10}, {Day: "2026-03-01", ShareKey: k, Seconds: 5}}); err != nil {
		t.Fatal(err)
	}
	shares, first, err := p.Shares("2026-03-18", "2026-03-18")
	if err != nil || first != "2026-03-18" || len(shares) != 2 {
		t.Fatalf("shares = %+v first=%q err=%v", shares, first, err)
	}
	if shares[0].Model != "" || shares[0].Seconds != 120 || shares[1].Model != "chat" || shares[1].Seconds != 90 {
		t.Fatalf("shares = %+v", shares)
	}
}
