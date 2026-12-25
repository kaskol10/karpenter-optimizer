package recommender

import (
	"context"
	"errors"
	"testing"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/spotmarket"
)

type everySpotOffer struct{}

func (everySpotOffer) Lookup(string) (spotmarket.Offer, bool) {
	return spotmarket.Offer{PricePerHour: 0.001}, true
}

// AWS_REGION is us-east-1 on purpose: it has built-in prices and family
// estimates, which must not leak into a Scaleway cluster.
func TestScalewayPrices(t *testing.T) {
	cfg := &config.Config{PricingProvider: "scaleway", ScalewayZone: "fr-par-2", AWSRegion: "us-east-1"}
	rec := &Recommender{
		config:     cfg,
		prices:     &fakePricingProvider{prices: map[string]float64{"POP2-2C-8G": 0.0735}, defaultPriceErr: errors.New("timeout")},
		spotMarket: everySpotOffer{},
	}
	for _, capacity := range []string{"on-demand", "spot"} {
		got, _ := rec.EstimateCostWithSource(context.Background(), []string{"POP2-2C-8G"}, capacity, 2)
		if got.Cost != 0.147 || got.Currency != "EUR" || got.Source != PricingSourceScaleway {
			t.Errorf("%s: %+v", capacity, got)
		}
	}
	for _, unknown := range []string{"m6i.large", "POP9-2C-8G"} {
		got, _ := rec.EstimateCostWithSource(context.Background(), []string{unknown}, "on-demand", 1)
		if got.Cost != 0 || got.Currency != "EUR" || got.Source != PricingSourceUnknown {
			t.Errorf("%s was given a price: %+v", unknown, got)
		}
	}
	if CurrencySymbol(cfg) != "€" {
		t.Errorf("symbol = %q", CurrencySymbol(cfg))
	}
}

func TestScalewayNeedsNoAWSClient(t *testing.T) {
	if NewRecommender(&config.Config{PricingProvider: "scaleway", ScalewayZone: "fr-par-1"}).prices == nil {
		t.Error("no price list")
	}
	if NewRecommender(&config.Config{PricingProvider: "scaleway", ScalewayZone: "paris"}).prices != nil {
		t.Error("a wrong zone must leave nodes unpriced")
	}
}
