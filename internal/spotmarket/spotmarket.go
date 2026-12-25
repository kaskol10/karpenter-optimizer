// Package spotmarket keeps a region's EC2 Spot market data: what each
// instance type costs on Spot now, and how often AWS took it back over the
// last month (AWS Spot Instance Advisor). It reads the public API of
// canispot.ai, or a server with the same API.
//
// Off unless configured. One request per refresh lists the whole region, so
// only the region name is sent, never the cluster's instance types. Without
// it, or while it is unreachable, Spot prices fall back to a share of the
// on-demand price and no interruption rate is shown.
package spotmarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// RefreshInterval is how long a listing is used before it is read again.
	RefreshInterval = time.Hour
	// RetryInterval is the wait after a failed read.
	RetryInterval = 10 * time.Minute
	// maxAge is how old the data itself may be. Older than this it is no
	// longer a market price, so it is not used.
	maxAge = 7 * 24 * time.Hour
	// maxBandAge is how old the interruption bands may be. AWS publishes them
	// apart from prices, sometimes months apart, and each one describes about
	// one month, so an older one says nothing about the risk now.
	maxBandAge = 30 * 24 * time.Hour
	// firstWait is how long a lookup waits for the first read, so the first
	// answers after a start do not show a different price from the rest.
	firstWait = 5 * time.Second
	// maxBody caps the response (a region is about 0.5 MB).
	maxBody = 16 << 20
)

// bandLabels are the Spot Instance Advisor's interruption bands.
var bandLabels = []string{"<5%", "5-10%", "10-15%", "15-20%", ">20%"}

// Offer is one instance type on the Spot market.
type Offer struct {
	// PricePerHour is the current Spot market price in USD, averaged over the
	// region's zones; 0 when there is no market price.
	PricePerHour float64
	// Band is the interruption band, 0 (<5%) to 4 (>20%); -1 when unknown.
	Band int
	// BandChange7d is the band minus the band a week ago; nil when unknown.
	BandChange7d *int
}

// BandLabel is the band as a range ("5-10%"), or "" when unknown.
func (o Offer) BandLabel() string {
	if o.Band < 0 || o.Band >= len(bandLabels) {
		return ""
	}
	return bandLabels[o.Band]
}

// Market is a concurrency-safe, periodically refreshed listing of one region.
type Market struct {
	base   *url.URL
	region string
	client *http.Client

	first     chan struct{} // closed after the first read, good or bad
	firstOnce sync.Once

	mu     sync.RWMutex
	offers map[string]Offer
	asOf   time.Time
	// bandsAsOf is when AWS published the interruption bands; zero when unknown.
	bandsAsOf time.Time
	failed    bool // the last read failed (logged once)
	oldBands  bool // the bands were too old to use (logged once)
}

// New returns a market that reads from baseURL ("https://canispot.ai"), or
// nil when it is off: no URL, or a China region, whose Spot market is not
// covered and is priced in another currency.
func New(baseURL, region string) (*Market, error) {
	if baseURL == "" || region == "" || strings.HasPrefix(region, "cn-") {
		return nil, nil
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, fmt.Errorf("spot market: %q is not an http(s) URL", baseURL)
	}
	return &Market{
		base:   base,
		region: region,
		client: &http.Client{Timeout: 30 * time.Second},
		first:  make(chan struct{}),
	}, nil
}

// Source is the host the data comes from, for attribution.
func (m *Market) Source() string {
	if m == nil {
		return ""
	}
	return m.base.Hostname()
}

// AsOf is when the data was collected; zero when there is none to use.
func (m *Market) AsOf() time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if time.Since(m.asOf) > maxAge {
		return time.Time{}
	}
	return m.asOf
}

// BandsAsOf is when AWS published the interruption bands; zero when there are
// none to use: too old, or of unknown date.
func (m *Market) BandsAsOf() time.Time {
	if m.AsOf().IsZero() {
		return time.Time{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if time.Since(m.bandsAsOf) > maxBandAge {
		return time.Time{}
	}
	return m.bandsAsOf
}

// Lookup finds an instance type. Its band is left unknown while the bands are
// too old to use; the price does not depend on them. It never fetches, but
// right after a start it waits a moment for the first read.
func (m *Market) Lookup(instanceType string) (Offer, bool) {
	if m == nil {
		return Offer{}, false
	}
	select {
	case <-m.first:
	default:
		timer := time.NewTimer(firstWait)
		defer timer.Stop()
		select {
		case <-m.first:
		case <-timer.C:
			// Do not hold up every later lookup too.
			m.firstOnce.Do(func() { close(m.first) })
		}
	}
	if m.AsOf().IsZero() {
		return Offer{}, false
	}
	noBands := m.BandsAsOf().IsZero()
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.offers[strings.ToLower(instanceType)]
	if ok && noBands {
		o.Band, o.BandChange7d = -1, nil
	}
	return o, ok
}

// Run reads the listing now and then on schedule, until ctx is cancelled.
func (m *Market) Run(ctx context.Context) {
	if m == nil {
		return
	}
	for {
		wait := RefreshInterval
		err := m.Refresh(ctx)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		if err != nil {
			wait = RetryInterval
			if !m.failed {
				log.Printf("Warning: %v (Spot prices are estimated once the last data is a week old; retrying every %s)", err, RetryInterval)
			}
		}
		m.failed = err != nil
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Refresh reads and replaces the listing. On error the previous one is kept.
func (m *Market) Refresh(ctx context.Context) error {
	defer m.firstOnce.Do(func() { close(m.first) })

	u := m.base.JoinPath("api", "v1", "rows")
	u.RawQuery = url.Values{"region": {m.region}, "os": {"Linux"}, "limit": {"0"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("spot market: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "karpenter-optimizer")
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("spot market: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("spot market: %s answered HTTP %d", m.Source(), resp.StatusCode)
	}
	offers, asOf, bandsAsOf, err := parse(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("spot market: %w", err)
	}
	if len(offers) == 0 {
		return fmt.Errorf("spot market: %s lists nothing for region %s", m.Source(), m.region)
	}
	m.mu.Lock()
	m.offers, m.asOf, m.bandsAsOf = offers, asOf, bandsAsOf
	wasOld := m.oldBands
	m.oldBands = time.Since(bandsAsOf) > maxBandAge
	warn := m.oldBands && !wasOld
	m.mu.Unlock()
	if warn {
		since := "on an unknown date"
		if !bandsAsOf.IsZero() {
			since = "on " + bandsAsOf.UTC().Format("2006-01-02")
		}
		log.Printf("Warning: spot market: interruption rates are not shown, AWS last published them %s; Spot prices are not affected", since)
	}
	return nil
}

func parse(r io.Reader) (offers map[string]Offer, asOf, bandsAsOf time.Time, err error) {
	var body struct {
		DataAsOf  time.Time  `json:"dataAsOf"`
		BandsAsOf *time.Time `json:"bandsAsOf"`
		Rows      []struct {
			InstanceType    string   `json:"instanceType"`
			EvictionRate    *int     `json:"evictionRate"`
			SpotUSDPerHour  *float64 `json:"spotUsdPerHour"`
			SpotPriceSource string   `json:"spotPriceSource"`
			BandChange7d    *int     `json:"bandChange7d"`
		} `json:"rows"`
	}
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("decode listing: %w", err)
	}
	if body.BandsAsOf != nil {
		bandsAsOf = *body.BandsAsOf
	}
	offers = make(map[string]Offer, len(body.Rows))
	for _, row := range body.Rows {
		o := Offer{Band: -1, BandChange7d: row.BandChange7d}
		if row.EvictionRate != nil && *row.EvictionRate >= 0 && *row.EvictionRate < len(bandLabels) {
			o.Band = *row.EvictionRate
		}
		// "estimated" rows are derived from an average saving, not a price
		// anyone paid; leave those to our own, labelled estimate.
		if row.SpotPriceSource == "market" && row.SpotUSDPerHour != nil && *row.SpotUSDPerHour > 0 {
			o.PricePerHour = *row.SpotUSDPerHour
		}
		offers[strings.ToLower(row.InstanceType)] = o
	}
	return offers, body.DataAsOf, bandsAsOf, nil
}
