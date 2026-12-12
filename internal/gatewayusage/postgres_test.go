package gatewayusage

import (
	"context"
	"math"
	"os"
	"testing"
	"time"
)

// TestPostgresStore runs against a real database when GATEWAY_USAGE_TEST_DSN
// is set, for example:
//
//	docker run --rm -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	GATEWAY_USAGE_TEST_DSN=postgres://postgres:pw@localhost:55432/postgres go test ./internal/gatewayusage/
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("GATEWAY_USAGE_TEST_DSN")
	if dsn == "" {
		t.Skip("GATEWAY_USAGE_TEST_DSN not set")
	}
	ctx := context.Background()
	p, err := NewPostgres(ctx, dsn, 40*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	if _, err := p.pool.Exec(ctx, `TRUNCATE gateway_usage_daily, gateway_usage_ttft`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC) }
	k2 := Key{Team: "acme", APIKey: "agentic:ana@acme.test:lap_top%", Model: "eu/chat-fast"}
	other := Key{Team: "globex", APIKey: "k9", Model: "eu/chat"}

	if first, err := p.FirstDay(); err != nil || first != "" {
		t.Fatalf("empty store first day = %q, %v", first, err)
	}
	// Two Adds on the same day accumulate; a day past retention is purged.
	if err := p.Add([]Delta{
		{Key: k1, Counters: Counters{Input: 1}, TS: now.Add(-60 * 24 * time.Hour)},
		{Key: k1, Counters: Counters{Input: 100, Cached: 60, Output: 10, Requests: 2, Spend: 1, SpendNoCache: 1.5}, TTFT: Buckets{0.5: 1, InfLe: 2}, TS: day(12)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Add([]Delta{
		{Key: k1, Counters: Counters{Input: 50, Cached: 40, Output: 5, Requests: 1, Failed: 1, Spend: 0.5, SpendNoCache: 0.8}, TTFT: Buckets{0.5: 1, InfLe: 1}, TS: day(12)},
		{Key: k2, Counters: Counters{Input: 400, Output: 40, Requests: 4, Spend: 2, SpendNoCache: 2}, TS: day(13)},
		{Key: other, TTFT: Buckets{InfLe: 3}, TS: day(13)}, // histogram only
	}); err != nil {
		t.Fatal(err)
	}
	if first, _ := p.FirstDay(); first != "2026-12-12" {
		t.Fatalf("first day = %q", first)
	}

	all := Query{From: "2026-12-01", To: "2026-12-31"}
	rows, err := p.Rows(all)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Day != "2026-12-12" || r.Key != k1 || r.Input != 150 || r.Cached != 100 || r.Failed != 1 || math.Abs(r.SpendNoCache-2.3) > 1e-9 {
		t.Fatalf("k1 row = %+v", r)
	}
	if r.TTFT[0.5] != 2 || r.TTFT[InfLe] != 3 {
		t.Fatalf("k1 ttft = %v", r.TTFT)
	}
	if g := Build(rows); g.Totals.Input != 550 || len(g.ByKey) != 3 || len(g.ByDay) != 2 {
		t.Fatalf("report = %+v", g)
	}

	count := func(q Query) int {
		rows, err := p.Rows(q)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	q := all
	q.Team = "acme"
	if n := count(q); n != 2 {
		t.Fatalf("team rows = %d", n)
	}
	q = all
	q.Keys = []string{"k1", "k9"}
	if n := count(q); n != 2 {
		t.Fatalf("keys rows = %d", n)
	}
	// The prefix is literal: % and _ in it are not wildcards.
	q = all
	q.KeyPrefix = "agentic:ana@acme.test:lap_top%"
	if n := count(q); n != 1 {
		t.Fatalf("prefix rows = %d", n)
	}
	q.KeyPrefix = "agentic:%"
	if n := count(q); n != 0 {
		t.Fatalf("a %% in the prefix must not match everything, rows = %d", n)
	}
	q = all
	q.KeyPrefix = "agentic:"
	q.Keys = []string{"k9"}
	if n := count(q); n != 2 {
		t.Fatalf("key or prefix rows = %d", n)
	}
	q = all
	q.Model = "eu/chat"
	if n := count(q); n != 2 {
		t.Fatalf("model rows = %d", n)
	}
	if n := count(Query{From: "2026-12-13", To: "2026-12-13"}); n != 2 {
		t.Fatalf("one day rows = %d", n)
	}
}
