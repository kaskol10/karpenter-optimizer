package footprintestimate

import (
	"context"
	"time"
)

const (
	// DefaultBackfillDays is how far back the first collection reaches; days
	// Prometheus no longer holds are skipped.
	DefaultBackfillDays = 90
	// rereadDays is how many of the latest days are estimated again, because
	// grid data is revised and may come late.
	rereadDays = 7
)

// Collector stores the days that can be estimated.
type Collector struct {
	Estimator    *Estimator
	Store        Store
	BackfillDays int
	Pause        time.Duration // between two stored days
	Now          func() time.Time
}

// Collect estimates every missing or recent day up to yesterday (UTC) and
// returns how many it stored. A day that cannot be estimated any more keeps
// what was stored for it. It stops at the first error.
func (c *Collector) Collect(ctx context.Context) (int, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	today := now().UTC().Truncate(24 * time.Hour)
	backfill := c.BackfillDays
	if backfill <= 0 {
		backfill = DefaultBackfillDays
	}
	from := today.AddDate(0, 0, -backfill)
	_, last, err := c.Store.Bounds()
	if err != nil {
		return 0, err
	}
	if l, err := time.Parse(DayLayout, last); err == nil {
		if reread := l.AddDate(0, 0, 1-rereadDays); reread.After(from) {
			from = reread
		}
	}
	stored := 0
	for day := from; day.Before(today); day = day.AddDate(0, 0, 1) {
		rows, ok, err := c.Estimator.Day(ctx, day)
		if err != nil {
			return stored, err
		}
		if !ok {
			continue
		}
		if err := c.Store.ReplaceDay(day.Format(DayLayout), rows); err != nil {
			return stored, err
		}
		stored++
		select {
		case <-ctx.Done():
			return stored, ctx.Err()
		case <-time.After(c.Pause):
		}
	}
	return stored, nil
}
