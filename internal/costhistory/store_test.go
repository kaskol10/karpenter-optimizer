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
	if first, err := s.First(); err != nil || first != "" {
		t.Errorf("first of an empty store: %q, %v", first, err)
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
	if first, err := s.First(); err != nil || first != "2026-01-09" {
		t.Errorf("first = %q, %v", first, err)
	}
	got, err := s.Rows("2025-01-01", "2026-01-09")
	if err != nil || len(got) != 2 || got[0] != row("2026-01-09", "db", 2) || got[1] != row("2026-01-09", "web", 4) {
		t.Errorf("rows = %+v, %v", got, err)
	}
	if got, _ := s.Rows("2026-01-10", "2026-01-10"); len(got) != 2 {
		t.Errorf("one day = %+v", got)
	}
	if ok, err := s.Fill("2026-01-09", []Row{row("2026-01-09", "web", 7)}); err != nil || ok {
		t.Errorf("a day that has rows was filled: %v, %v", ok, err)
	}
	if ok, err := s.Fill("2026-01-08", []Row{row("2026-01-08", "web", 7), row("2026-01-08", "db", 1)}); err != nil || !ok {
		t.Errorf("an empty day was not filled: %v, %v", ok, err)
	}
	if got, _ := s.Rows("2026-01-08", "2026-01-09"); len(got) != 4 || got[1] != row("2026-01-08", "web", 7) || got[3] != row("2026-01-09", "web", 4) {
		t.Errorf("after filling = %+v", got)
	}
	if last, err := s.Last(); err != nil || !last.Equal(testNow().Add(2*time.Minute)) {
		t.Errorf("filling moved last to %v, %v", last, err)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
}

func testNow() time.Time { return time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC) }

func TestMemStore(t *testing.T) {
	m := NewMemStore(Retention{Age: 7 * day})
	m.now = testNow
	testStore(t, m)
	m = NewMemStore(Retention{})
	m.now = testNow
	testRetention(t, m, &m.retention)
}

// TestPostgresStore runs against a real database when COST_HISTORY_TEST_DSN is
// set.
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("COST_HISTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("COST_HISTORY_TEST_DSN not set")
	}
	p, err := NewPostgres(context.Background(), dsn, Retention{Age: 7 * day})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(context.Background(), `TRUNCATE cost_daily`); err != nil {
		t.Fatal(err)
	}
	p.now = testNow
	testRetention(t, p, &p.retention)
	if _, err := p.pool.Exec(context.Background(), `TRUNCATE cost_daily`); err != nil {
		t.Fatal(err)
	}
	p.retention = Retention{Age: 7 * day}
	testStore(t, p)
}

// testRetention gives a store five days of two rows and then less room.
func testRetention(t *testing.T, s Store, r *Retention) {
	t.Helper()
	days := []string{"2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09", "2026-01-10"}
	var oneDay int64
	*r = DefaultRetention
	for _, d := range days {
		rows := []Row{{Day: d, Kind: Workload, Namespace: "shop", Name: "web", Cost: 1}, {Day: d, Kind: Workload, Namespace: "shop", Name: "búsqueda", Cost: 1}}
		oneDay = rows[0].bytes() + rows[1].bytes()
		if err := s.Add(testNow(), rows); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		r    Retention
		kept int
	}{
		{"all fit", Retention{Age: 30 * day, Bytes: 5 * oneDay}, 5},
		{"a byte short", Retention{Age: 30 * day, Bytes: 5*oneDay - 1}, 4},
		{"the same again deletes no more", Retention{Age: 30 * day, Bytes: 5*oneDay - 1}, 4},
		{"the age is first", Retention{Age: 2 * day, Bytes: 4 * oneDay}, 3},
		{"the size is first", Retention{Age: 2 * day, Bytes: 2 * oneDay}, 2},
		{"never today", Retention{Age: time.Hour, Bytes: 1}, 1},
	} {
		*r = c.r
		if err := s.Add(testNow(), nil); err != nil {
			t.Fatal(err)
		}
		rows, err := s.Rows(days[0], days[4])
		if err != nil || len(rows) != 2*c.kept || rows[0].Day != days[5-c.kept] {
			t.Errorf("%s: %d rows from %+v, %v; want %d days", c.name, len(rows), rows, err, c.kept)
		}
	}
}

func TestParseRetention(t *testing.T) {
	for _, c := range []struct {
		age, size string
		want      Retention
		days      int
		text      string
		wrong     bool
	}{
		{"", "", DefaultRetention, 400, "400d", false},
		{"0", "0", DefaultRetention, 400, "400d", false},
		{" 4d ", "50gb", Retention{4 * day, 50 << 30}, 4, "4d or 53687091200 bytes, whichever is first", false},
		{"2w", "512MB", Retention{14 * day, 512 << 20}, 14, "2w or 536870912 bytes, whichever is first", false},
		{"1y", "1GiB", Retention{365 * day, 1 << 30}, 365, "1y or 1073741824 bytes, whichever is first", false},
		{"36h", "900B", Retention{36 * time.Hour, 900}, 2, "1d12h or 900 bytes, whichever is first", false},
		{"4 days", "", DefaultRetention, 400, "400d", true},
		{"-4d", "", DefaultRetention, 400, "400d", true},
		{"4d", "50", Retention{Age: 4 * day}, 4, "4d", true},
		{"4d", "9999999PB", Retention{Age: 4 * day}, 4, "4d", true},
	} {
		got, err := ParseRetention(c.age, c.size)
		if got != c.want || (err != nil) != c.wrong || got.Days() != c.days || got.String() != c.text {
			t.Errorf("%q, %q = %v (%d days), %v", c.age, c.size, got, got.Days(), err)
		}
	}
}
