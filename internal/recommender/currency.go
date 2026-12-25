package recommender

import (
	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/scalewayprices"
)

// Currency is the ISO code of every cost this app reports. Prices are shown
// as the provider lists them, never converted.
func Currency(cfg *config.Config) string {
	if cfg.OnScaleway() {
		return scalewayprices.Currency
	}
	return awspricing.PricingCurrencyForRegion(cfg.AWSRegion)
}

// CurrencySymbol is the symbol of Currency.
func CurrencySymbol(cfg *config.Config) string {
	switch Currency(cfg) {
	case "CNY":
		return "CN¥"
	case "EUR":
		return "€"
	}
	return "$"
}
