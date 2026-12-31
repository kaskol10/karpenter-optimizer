package scalewayprices

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

// LoadBalancerPrices is the list price of an hour of a load balancer in EUR, by
// offer (LB-S). Traffic is included in it. After a failed read the old prices
// are kept.
func (c *Catalog) LoadBalancerPrices(context.Context) (map[string]float64, error) {
	c.balancerMu.Lock()
	defer c.balancerMu.Unlock()
	now := time.Now()
	if (c.balancers == nil || now.Sub(c.balancersAt) > maxAge) && !now.Before(c.balancersRetry) {
		// Not the caller's context: the read serves every caller.
		ctx, cancel := context.WithTimeout(context.Background(), volumeTimeout)
		prices, err := c.loadBalancers(ctx)
		cancel()
		if err != nil {
			c.balancersErr, c.balancersRetry = err, now.Add(retryAfter)
			log.Printf("Warning: %v (trying again in %s)", err, retryAfter)
		} else {
			c.balancers, c.balancersAt, c.balancersErr = prices, now, nil
		}
	}
	if c.balancers == nil {
		return nil, c.balancersErr
	}
	return c.balancers, nil
}

// loadBalancers reads them. The catalogue lists the price of an hour with the
// unit "node".
func (c *Catalog) loadBalancers(ctx context.Context) (map[string]float64, error) {
	prices := map[string]float64{}
	inZone := map[string]bool{}
	err := c.each(ctx, "load_balancer", func(p product) {
		if !strings.HasPrefix(p.Locality.Zone, c.region+"-") || !strings.HasPrefix(p.Product, "LB-") || p.Price.Retail.Currency != Currency || p.Unit.Unit != "node" || p.Unit.Size <= 0 {
			return
		}
		price := p.retail() / p.Unit.Size
		if price <= 0 {
			return
		}
		here := p.Locality.Zone == c.zone
		// As for Instances: the price of the zone, or the lowest in the region.
		if old, ok := prices[p.Product]; !ok || (here && !inZone[p.Product]) || (here == inZone[p.Product] && price < old) {
			prices[p.Product], inZone[p.Product] = price, here
		}
	})
	if err != nil {
		return nil, err
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("scaleway prices: no load balancers are listed for %s", c.region)
	}
	return prices, nil
}
