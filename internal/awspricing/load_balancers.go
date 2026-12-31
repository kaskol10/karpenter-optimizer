package awspricing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// balancerFamilies are the load balancers by their type in
// kubernetes.LoadBalancer.
var balancerFamilies = map[string]string{
	"Load Balancer-Network":     "network",
	"Load Balancer-Application": "application",
	"Load Balancer":             "classic",
}

// balancerHours is the hours of one in the region itself: not on Outposts, and
// not the part for trust stores (EU-TS-LoadBalancerUsage).
var balancerHours = regexp.MustCompile(`^([A-Z0-9]+-)?LoadBalancerUsage$`)

const (
	balancerIndexLimit = 32 << 20 // it is some 20 KB
	balancerTimeout    = 10 * time.Second
)

type balancerPrices struct {
	mu      sync.Mutex // held while reading
	prices  map[string]float64
	readAt  time.Time
	retryAt time.Time
	err     error
}

// LoadBalancerPrices is the list price of an hour of a load balancer, by type.
// What it charges for traffic (LCU) is apart. The list is public and needs no
// key. After a failed read the old prices are kept.
func (c *Client) LoadBalancerPrices(context.Context) (map[string]float64, error) {
	b := &c.balancers
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if (b.prices == nil || now.Sub(b.readAt) > catalogTTL) && !now.Before(b.retryAt) {
		// Not the caller's context: the read serves every caller.
		ctx, cancel := context.WithTimeout(context.Background(), balancerTimeout)
		prices, err := c.readBalancerPrices(ctx)
		cancel()
		if err != nil {
			b.err, b.retryAt = err, now.Add(catalogRetryAfter)
			log.Printf("Warning: %v (trying again in %s)", err, catalogRetryAfter)
		} else {
			b.prices, b.readAt, b.err = prices, now, nil
		}
	}
	if b.prices == nil {
		return nil, b.err
	}
	return b.prices, nil
}

func (c *Client) readBalancerPrices(ctx context.Context) (map[string]float64, error) {
	fail := func(err error) (map[string]float64, error) {
		return nil, fmt.Errorf("load balancer prices of %s: %w", c.region, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/offers/v1.0/aws/AWSELB/current/%s/index.json", c.baseURL, c.region), nil)
	if err != nil {
		return fail(err)
	}
	resp, err := c.longHttpClient.Do(req)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("the list answered HTTP %d", resp.StatusCode))
	}
	var index struct {
		Products map[string]indexProduct `json:"products"`
		Terms    struct {
			OnDemand map[string]map[string]indexTerm `json:"OnDemand"`
		} `json:"terms"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, balancerIndexLimit)).Decode(&index); err != nil {
		return fail(err)
	}
	currency := PricingCurrencyForRegion(c.region)
	prices := map[string]float64{}
	for sku, p := range index.Products {
		kind := balancerFamilies[p.ProductFamily]
		if kind == "" || !balancerHours.MatchString(p.Attributes.UsageType) {
			continue
		}
		for _, term := range index.Terms.OnDemand[sku] {
			for _, dim := range term.PriceDimensions {
				if price, err := strconv.ParseFloat(dim.PricePerUnit[currency], 64); err == nil && price > 0 {
					prices[kind] = max(prices[kind], price)
				}
			}
		}
	}
	if len(prices) == 0 {
		return fail(fmt.Errorf("nothing is listed"))
	}
	return prices, nil
}
