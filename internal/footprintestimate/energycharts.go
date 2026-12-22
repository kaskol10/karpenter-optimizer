package footprintestimate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultEnergyChartsURL is Fraunhofer ISE's Energy-Charts API: how each
// European country generated its electricity, without a key. Only a country
// and dates are sent.
//
// The generation data is CC BY 4.0 (attribution: energy-charts.info), stated
// in every answer. The API also has a ready-made CO2 intensity (/co2eq): it
// is not used on purpose, because it states no licence and the site's own
// terms forbid commercial use.
const DefaultEnergyChartsURL = "https://api.energy-charts.info"

// minGridCoverage is how much of the day must be published for its average
// to stand for the day.
const minGridCoverage = 0.75

// The API is free and limits how often it is asked, so a month is read at
// once and reused for the days after it in the same pass.
const (
	gridChunkDays = 30
	gridCacheTTL  = time.Hour
)

// EnergyCharts is a GridSource: the emissions of what the country generated
// that day over the electricity generated. Imports are not counted.
type EnergyCharts struct {
	URL    string // DefaultEnergyChartsURL when empty
	Client *http.Client
	Now    func() time.Time

	mu    sync.Mutex
	cache map[string]gridChunk // by country
}

// gridChunk is the daily averages of the days from..to (to excluded).
type gridChunk struct {
	from, to, fetched time.Time
	days              map[string]float64
}

func (e *EnergyCharts) Day(ctx context.Context, country string, day time.Time) (float64, bool, error) {
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	start := day.UTC().Truncate(24 * time.Hour)
	e.mu.Lock()
	defer e.mu.Unlock()
	c, hit := e.cache[country]
	if !hit || start.Before(c.from) || !start.Before(c.to) || now.Sub(c.fetched) > gridCacheTTL {
		to := start.AddDate(0, 0, gridChunkDays)
		if end := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1); to.After(end) && end.After(start) {
			to = end
		}
		days, err := e.fetch(ctx, country, start, to)
		if err != nil {
			return 0, false, err
		}
		c = gridChunk{from: start, to: to, fetched: now, days: days}
		if e.cache == nil {
			e.cache = map[string]gridChunk{}
		}
		e.cache[country] = c
	}
	v, ok := c.days[start.Format(DayLayout)]
	return v, ok, nil
}

// fetch returns the average of every day that is published well enough.
func (e *EnergyCharts) fetch(ctx context.Context, country string, from, to time.Time) (map[string]float64, error) {
	base := strings.TrimRight(e.URL, "/")
	if base == "" {
		base = DefaultEnergyChartsURL
	}
	q := url.Values{
		"country": {country},
		"start":   {strconv.FormatInt(from.Unix(), 10)},
		"end":     {strconv.FormatInt(to.Unix()-1, 10)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v2/public_power?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("energy-charts: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("energy-charts: %s: HTTP %d", country, resp.StatusCode)
	}
	var out struct {
		Data []struct {
			Timestamp time.Time           `json:"timestamp"`
			Values    map[string]*float64 `json:"values"` // MW per source; null = not published
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("energy-charts: %s: decode: %w", country, err)
	}
	// Coverage is counted in hours: the resolution differs per country, and
	// slots not published yet are left out or null.
	type acc struct {
		known, unknown, grams float64
		hours                 map[int64]bool
	}
	accs := map[string]*acc{}
	for _, slot := range out.Data {
		var known, unknown, grams float64
		for id, mw := range slot.Values {
			if mw == nil || *mw <= 0 || notGeneration(id) {
				continue
			}
			if factor, ok := gridFactors[id]; ok {
				known += *mw
				grams += *mw * factor
			} else {
				unknown += *mw
			}
		}
		if known == 0 {
			continue
		}
		d := slot.Timestamp.UTC().Format(DayLayout)
		a := accs[d]
		if a == nil {
			a = &acc{hours: map[int64]bool{}}
			accs[d] = a
		}
		a.known += known
		a.unknown += unknown
		a.grams += grams
		a.hours[slot.Timestamp.Unix()/3600] = true
	}
	days := map[string]float64{}
	for d, a := range accs {
		if float64(len(a.hours)) >= 24*minGridCoverage && a.unknown <= maxUnknownShare*(a.known+a.unknown) {
			days[d] = a.grams / a.known / 1000
		}
	}
	return days, nil
}
