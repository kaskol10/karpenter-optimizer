// Package scalewayprices reads what Scaleway Instances and volumes cost from Scaleway's
// public Product Catalog API. It needs no key, and the whole list is read at
// once, so the cluster's instance types are never sent.
//
// Only list prices exist here: Scaleway has no Spot market.
package scalewayprices

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/karpenter-optimizer/internal/awspricing"
)

const (
	defaultURL = "https://api.scaleway.com/product-catalog/v2alpha1/public-catalog/products"
	// Currency of every price in the catalogue; others are skipped.
	Currency = "EUR"

	// maxAge is how long a list is used before it is read again. A new price
	// starts at midnight, and what ran since is counted at the old one.
	maxAge = 4 * time.Hour
	// retryAfter is the wait after a failed read.
	retryAfter = 5 * time.Minute
	// loadTimeout covers all pages (about 11).
	loadTimeout = 45 * time.Second
	pageSize    = 100 // the API's maximum
	maxPages    = 100
	maxBody     = 8 << 20
	// volumeTimeout is short: a page waits for it, and it is one small page.
	volumeTimeout = 10 * time.Second

	// Volumes are listed by the decimal gigabyte, and billed by the hour for
	// their size: https://www.scaleway.com/en/docs/block-storage/faq/
	hoursPerMonth = 730
	gbPerGiB      = float64(1<<30) / 1e9
)

var zonePattern = regexp.MustCompile(`^[a-z]+-[a-z]+-[0-9]+$`)

type offer struct {
	price  float64 // EUR per hour
	spec   awspricing.InstanceSpec
	inZone bool // listed in the configured zone itself
}

// Catalog holds the prices of one zone. It reads them on first use.
type Catalog struct {
	url    string
	zone   string
	region string
	client *http.Client

	mu       sync.Mutex // held while reading, so callers share one read
	offers   map[string]offer
	loadedAt time.Time
	retryAt  time.Time
	err      error

	volumeMu     sync.Mutex // held while reading
	volumes      map[string]float64
	volumesAt    time.Time
	volumesRetry time.Time
	volumesErr   error

	balancerMu     sync.Mutex // held while reading
	balancers      map[string]float64
	balancersAt    time.Time
	balancersRetry time.Time
	balancersErr   error
}

// New returns the catalogue of a zone such as "fr-par-2".
func New(zone string) (*Catalog, error) {
	if !zonePattern.MatchString(zone) {
		return nil, fmt.Errorf("scaleway prices: %q is not a zone such as fr-par-1", zone)
	}
	return &Catalog{
		url:    defaultURL,
		zone:   zone,
		region: zone[:strings.LastIndex(zone, "-")],
		client: &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// GetProductPrice is the list price in EUR per hour. The capacity type is
// ignored: Scaleway sells no Spot capacity.
func (c *Catalog) GetProductPrice(_ context.Context, instanceType, _ string) (float64, error) {
	offers, err := c.current()
	if err != nil {
		return 0, err
	}
	o, ok := offers[strings.ToLower(instanceType)]
	if !ok {
		return 0, fmt.Errorf("%w: %s in Scaleway %s", awspricing.ErrNoPricingFound, instanceType, c.region)
	}
	return o.price, nil
}

// InstanceSpec is the size of a type; ok is false when the catalogue does not
// give it, as for retired types.
func (c *Catalog) InstanceSpec(instanceType string) (awspricing.InstanceSpec, bool) {
	offers, err := c.current()
	if err != nil {
		return awspricing.InstanceSpec{}, false
	}
	o, ok := offers[strings.ToLower(instanceType)]
	return o.spec, ok && o.spec.VCPU > 0 && o.spec.MemoryGiB > 0
}

// GetAvailableEC2InstanceTypes is always empty: these are not EC2 types, and
// the sizing rules only know EC2 families.
func (c *Catalog) GetAvailableEC2InstanceTypes(context.Context, string) ([]string, error) {
	return nil, nil
}

// current returns the prices, reading them when there are none or they are
// old. After a failed read the old ones are kept.
func (c *Catalog) current() (map[string]offer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if (c.offers == nil || now.Sub(c.loadedAt) > maxAge) && !now.Before(c.retryAt) {
		// Not the caller's context: the read serves every caller.
		ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
		offers, err := c.load(ctx)
		cancel()
		if err != nil {
			c.err, c.retryAt = err, now.Add(retryAfter)
			log.Printf("Warning: %v (trying again in %s)", err, retryAfter)
		} else {
			c.offers, c.loadedAt, c.err = offers, now, nil
		}
	}
	if c.offers == nil {
		return nil, c.err
	}
	return c.offers, nil
}

// volumeSKUs are the block storage products by the type a volume has in
// kubernetes.Volume. Their SKU ends with the zone.
var volumeSKUs = map[string]string{
	"/storage/block/volume-low-latency-5k/":  "sbs-5k",
	"/storage/block/volume-low-latency-15k/": "sbs-15k",
}

// VolumePrices is the list price of a GiB for a month in EUR, by volume type.
// It is read apart from the Instances, and after a failed read the old prices
// are kept.
func (c *Catalog) VolumePrices(context.Context) (map[string]float64, error) {
	c.volumeMu.Lock()
	defer c.volumeMu.Unlock()
	now := time.Now()
	if (c.volumes == nil || now.Sub(c.volumesAt) > maxAge) && !now.Before(c.volumesRetry) {
		// Not the caller's context: the read serves every caller.
		ctx, cancel := context.WithTimeout(context.Background(), volumeTimeout)
		volumes, err := c.loadVolumes(ctx)
		cancel()
		if err != nil {
			c.volumesErr, c.volumesRetry = err, now.Add(retryAfter)
			log.Printf("Warning: %v (trying again in %s)", err, retryAfter)
		} else {
			c.volumes, c.volumesAt, c.volumesErr = volumes, now, nil
		}
	}
	if c.volumes == nil {
		return nil, c.volumesErr
	}
	return c.volumes, nil
}

func (c *Catalog) loadVolumes(ctx context.Context) (map[string]float64, error) {
	prices := map[string]float64{}
	inZone := map[string]bool{}
	err := c.each(ctx, "block_storage", func(p product) {
		if !strings.HasPrefix(p.Locality.Zone, c.region+"-") || p.Price.Retail.Currency != Currency || p.Unit.Unit != "gigabyte" || p.Unit.Size <= 0 {
			return
		}
		kind := volumeSKUs[strings.TrimSuffix(p.SKU, p.Locality.Zone)]
		price := p.retail() / p.Unit.Size * gbPerGiB * hoursPerMonth
		if kind == "" || price <= 0 {
			return
		}
		here := p.Locality.Zone == c.zone
		// As for Instances: the price of the zone, or the lowest in the region.
		if old, ok := prices[kind]; !ok || (here && !inZone[kind]) || (here == inZone[kind] && price < old) {
			prices[kind], inZone[kind] = price, here
		}
	})
	if err != nil {
		return nil, err
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("scaleway prices: no volumes are listed for %s", c.region)
	}
	return prices, nil
}

type product struct {
	SKU      string `json:"sku"`
	Category string `json:"product_category"`
	Product  string `json:"product"`
	Locality struct {
		Zone string `json:"zone"`
	} `json:"locality"`
	Price struct {
		Retail struct {
			Currency string `json:"currency_code"`
			Units    int64  `json:"units"`
			Nanos    int64  `json:"nanos"`
		} `json:"retail_price"`
	} `json:"price"`
	Unit struct {
		Unit string  `json:"unit"`
		Size float64 `json:"size"`
	} `json:"unit_of_measure"`
	Properties struct {
		Hardware struct {
			CPU struct {
				Arch    string `json:"arch"`
				Virtual struct {
					Count float64 `json:"count"`
				} `json:"virtual"`
			} `json:"cpu"`
			RAM struct {
				Size float64 `json:"size"`
			} `json:"ram"`
			GPU struct {
				Count float64 `json:"count"`
			} `json:"gpu"`
		} `json:"hardware"`
		Instance struct {
			OfferID string `json:"offer_id"`
		} `json:"instance"`
	} `json:"properties"`
}

func (p product) retail() float64 {
	return float64(p.Price.Retail.Units) + float64(p.Price.Retail.Nanos)/1e9
}

// perHour is the hourly price; 0 when it cannot be told. GPU Instances are
// listed per minute, the others per hour.
func (p product) perHour() float64 {
	if p.Price.Retail.Currency != Currency || p.Unit.Size <= 0 {
		return 0
	}
	price := p.retail() / p.Unit.Size
	switch p.Unit.Unit {
	case "hour":
		return price
	case "minute":
		return price * 60
	}
	return 0
}

func (p product) offer(zone string) offer {
	arch := ""
	switch p.Properties.Hardware.CPU.Arch {
	case "x64":
		arch = "amd64"
	case "arm64":
		arch = "arm64"
	}
	price := p.perHour()
	return offer{
		price:  price,
		inZone: p.Locality.Zone == zone,
		spec: awspricing.InstanceSpec{
			Architecture:  arch,
			VCPU:          p.Properties.Hardware.CPU.Virtual.Count,
			MemoryGiB:     p.Properties.Hardware.RAM.Size / (1 << 30),
			OnDemandPrice: price,
			HasGPU:        p.Properties.Hardware.GPU.Count > 0,
		},
	}
}

func (c *Catalog) load(ctx context.Context) (map[string]offer, error) {
	offers := map[string]offer{}
	err := c.each(ctx, "instance", func(p product) {
		if p.Category == "Instance" && strings.HasPrefix(p.Locality.Zone, c.region+"-") {
			c.add(offers, p)
		}
	})
	if err != nil {
		return nil, err
	}
	if len(offers) == 0 {
		return nil, fmt.Errorf("scaleway prices: nothing is listed for %s", c.region)
	}
	return offers, nil
}

// each reads every page of a kind of product. An incomplete list is an error.
func (c *Catalog) each(ctx context.Context, kind string, do func(product)) error {
	for page, seen := 1, 0; page <= maxPages; page++ {
		products, total, err := c.page(ctx, kind, page)
		if err != nil {
			return fmt.Errorf("scaleway prices: %w", err)
		}
		for _, p := range products {
			do(p)
		}
		seen += len(products)
		if seen >= total {
			return nil
		}
		if len(products) == 0 || page == maxPages {
			return fmt.Errorf("scaleway prices: the list stopped at %d of %d products", seen, total)
		}
	}
	return nil
}

// add keeps the price in the configured zone. A type that is not sold there
// must run in another zone of the region, and takes its lowest price there.
func (c *Catalog) add(offers map[string]offer, p product) {
	o := p.offer(c.zone)
	if o.price <= 0 {
		return // retired types can be listed at 0
	}
	// A few old types have an ID that differs from the name (VC1L, VC1-L).
	for _, name := range []string{p.Product, p.Properties.Instance.OfferID} {
		key := strings.ToLower(name)
		if key == "" {
			continue
		}
		old, exists := offers[key]
		if !exists || (o.inZone && !old.inZone) || (o.inZone == old.inZone && o.price < old.price) {
			offers[key] = o
		}
	}
}

func (c *Catalog) page(ctx context.Context, kind string, page int) ([]product, int, error) {
	query := url.Values{
		"product_types": {kind},
		"page_size":     {strconv.Itoa(pageSize)},
		"page":          {strconv.Itoa(page)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"?"+query.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "karpenter-optimizer")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("the catalogue answered HTTP %d", resp.StatusCode)
	}
	var body struct {
		Products []product `json:"products"`
		Total    int       `json:"total_count"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return nil, 0, fmt.Errorf("decode the catalogue: %w", err)
	}
	return body.Products, body.Total, nil
}
