package usage

import (
	"context"
	"os"
	"testing"
)

// TestPostgresDays runs against a real database when USAGE_DAYS_TEST_DSN is set.
func TestPostgresDays(t *testing.T) {
	dsn := os.Getenv("USAGE_DAYS_TEST_DSN")
	if dsn == "" {
		t.Skip("USAGE_DAYS_TEST_DSN not set")
	}
	ctx := context.Background()
	p, err := NewPostgresDays(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.pool.Exec(ctx, `TRUNCATE container_usage_daily`); err != nil {
		t.Fatal(err)
	}
	day := &ContainerDay{Coverage: 0.5, Containers: map[string]PodUsage{"shop/web-1/app": {CPUCores: 0.25, MemoryGiB: 2}}}
	for _, date := range []string{"2030-01-01", "2030-01-02", "2030-01-03"} {
		if err := p.Save(ctx, date, day, "2030-01-02"); err != nil {
			t.Fatal(err)
		}
	}
	day.Coverage = 1
	if err := p.Save(ctx, "2030-01-03", day, "2030-01-02"); err != nil {
		t.Fatal(err)
	}
	got, err := p.Load(ctx, "2030-01-01")
	if err != nil || len(got) != 2 {
		t.Fatalf("Load = %+v, %v, want the last two days", got, err)
	}
	if d := got["2030-01-03"]; d == nil || d.Coverage != 1 || d.Containers["shop/web-1/app"].MemoryGiB != 2 {
		t.Errorf("day = %+v", d)
	}
	if got, _ := p.Load(ctx, "2030-01-03"); len(got) != 1 {
		t.Errorf("from the last day: %d days", len(got))
	}
}
