package footprint

import (
	"context"
	"time"
)

const (
	// DefaultBackfillDays is how far back the first collection reaches.
	DefaultBackfillDays = 90
	// rereadDays is how many of the latest days are read again on every
	// collection, because providers revise what they published.
	rereadDays = 7
)

// Collector copies a provider's days into a store.
type Collector struct {
	Provider Provider
	Store    Store
	// BackfillDays is how far back to go when the store is empty
	// (DefaultBackfillDays when zero).
	BackfillDays int
	// Pause between two requests to the provider.
	Pause time.Duration
	Now   func() time.Time
}

// Collect reads every day that is missing or may have been revised, up to
// yesterday (UTC), and returns how many days it stored. It stops at the
// first error: the next collection starts again from the same place.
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
	if _, last, err := c.Store.Bounds(); err != nil {
		return 0, err
	} else if last != "" {
		if l, err := time.Parse(DayLayout, last); err == nil {
			if reread := l.AddDate(0, 0, 1-rereadDays); reread.After(from) {
				from = reread
			}
		}
	}
	stored := 0
	for day := from; day.Before(today); day = day.AddDate(0, 0, 1) {
		if stored > 0 && c.Pause > 0 {
			select {
			case <-ctx.Done():
				return stored, ctx.Err()
			case <-time.After(c.Pause):
			}
		}
		rows, ok, err := c.Provider.Day(ctx, day)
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
	}
	return stored, nil
}
