package costhistory

import (
	"context"
	"os"
	"testing"
	"time"
)

func testStore(t *testing.T, s Store) {
	t.Helper()
	row := func(day, name string, cost float64) Row {
		return Row{Day: day, Kind: Workload, Namespace: "shop", Name: name, Cost: cost, Units: cost * 2}
	}
	if last, err := s.Last(); err != nil || !last.IsZero() {
		t.Errorf("last of an empty store = %v, %v", last, err)
	}
	for i, rows := range [][]Row{
		{row("2025-12-30", "web", 1)}, // over the retention once the next is added
		{row("2026-01-09", "web", 1), row("2026-01-09", "db", 2)},
		{row("2026-01-09", "web", 3), row("2026-01-10", "web", 5)},
	} {
		if err := s.Add(testNow().Add(time.Duration(i)*time.Minute), rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Add(testNow().Add(-time.Hour), []Row{row("2026-01-10", "db", 1)}); err != nil { // comes late
		t.Fatal(err)
	}
	if last, err := s.Last(); err != nil || !last.Equal(testNow().Add(2*time.Minute)) {
		t.Errorf("last = %v, %v", last, err)
	}
	got, err := s.Rows("2025-01-01", "2026-01-09")
	if err != nil || len(got) != 2 || got[0] != row("2026-01-09", "db", 2) || got[1] != row("2026-01-09", "web", 4) {
		t.Errorf("rows = %+v, %v", got, err)
	}
	if got, _ := s.Rows("2026-01-10", "2026-01-10"); len(got) != 2 {
		t.Errorf("one day = %+v", got)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
}

func testNow() time.Time { return time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC) }

func TestMemStore(t *testing.T) {
	m := NewMemStore(7 * 24 * time.Hour)
	m.now = testNow
	testStore(t, m)
}

// TestPostgresStore runs against a real database when COST_HISTORY_TEST_DSN is
// set.
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("COST_HISTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("COST_HISTORY_TEST_DSN not set")
	}
	p, err := NewPostgres(context.Background(), dsn, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(context.Background(), `TRUNCATE cost_daily`); err != nil {
		t.Fatal(err)
	}
	p.now = testNow
	testStore(t, p)
}
