package footprintestimate

import (
	"cmp"
	"context"
	"maps"
	"slices"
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

	// What Provisional worked out before, by day, and the grid it was for:
	// a day is a handful of heavy Prometheus queries.
	provisional     map[string][]Row
	provisionalGrid knownGrid
}

// knownGrid has one intensity per country, whatever the day.
type knownGrid map[string]float64

func (g knownGrid) Day(_ context.Context, country string, _ time.Time) (float64, bool, error) {
	v, ok := g[country]
	return v, ok, nil
}

// Provisional estimates the days after the last stored one, up to yesterday
// (UTC), with the average grid intensity of the last week that is stored. The
// grid data comes a day late, or not at all while its source is down, and a
// total without those days looks like a lower footprint. Nothing is stored:
// Collect does that with the real data. Not safe to call twice at once.
func (c *Collector) Provisional(ctx context.Context) ([]Row, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	_, last, err := c.Store.Bounds()
	if err != nil || last == "" {
		return nil, err
	}
	lastDay, err := time.Parse(DayLayout, last)
	if err != nil {
		return nil, err
	}
	stored, err := c.Store.Rows(lastDay.AddDate(0, 0, 1-rereadDays).Format(DayLayout), last)
	if err != nil {
		return nil, err
	}
	if grid := averageGrid(stored); c.provisional == nil || !maps.Equal(grid, c.provisionalGrid) {
		c.provisional, c.provisionalGrid = map[string][]Row{}, grid
	}
	e := *c.Estimator
	e.Grid = c.provisionalGrid
	today := now().UTC().Truncate(24 * time.Hour)
	var out []Row
	for day := lastDay.AddDate(0, 0, 1); day.Before(today); day = day.AddDate(0, 0, 1) {
		name := day.Format(DayLayout)
		rows, done := c.provisional[name]
		if !done {
			var ok bool
			if rows, ok, err = e.Day(ctx, day); err != nil {
				return out, err
			}
			if !ok {
				continue
			}
			for i := range rows {
				rows[i].Provisional = true
			}
			c.provisional[name] = rows
		}
		out = append(out, rows...)
	}
	return out, nil
}

// averageGrid is the mean of the daily intensities in rows, by country. Each
// day counts once, however many nodes it had.
func averageGrid(rows []Row) knownGrid {
	type key struct{ country, day string }
	days := map[key]float64{}
	for _, r := range rows {
		if country := awsRegions[r.Region].Country; r.Reason == "" && country != "" {
			days[key{country, r.Day}] = r.GridKgPerKWh
		}
	}
	// In day order: sums of floats in another order differ in the last digit,
	// which would look like another grid.
	keys := slices.SortedFunc(maps.Keys(days), func(a, b key) int { return cmp.Or(cmp.Compare(a.country, b.country), cmp.Compare(a.day, b.day)) })
	sum, n := map[string]float64{}, map[string]float64{}
	for _, k := range keys {
		sum[k.country] += days[k]
		n[k.country]++
	}
	out := knownGrid{}
	for country, s := range sum {
		out[country] = s / n[country]
	}
	return out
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
