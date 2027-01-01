package api

import (
	"context"
	"log"
	"time"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

const (
	placesTries   = 3
	placesTimeout = 5 * time.Second
)

// PriceList says whose prices are in use and why.
type PriceList struct {
	Provider string `json:"provider"` // "aws" or "scaleway"
	Location string `json:"location"` // AWS region or Scaleway zone
	Currency string `json:"currency"`
	// From is "settings", "nodes" (where most of them run) or "default" (not
	// set, and the nodes do not say).
	From string `json:"from"`
	// Warning says that these are not the prices of where the nodes run.
	Warning string `json:"warning,omitempty"`
}

func priceList(cfg *config.Config) PriceList {
	list := PriceList{Provider: config.ProviderAWS, Location: cfg.AWSRegion, Currency: recommender.Currency(cfg), From: cfg.PricesFrom, Warning: cfg.PricesWarning}
	if cfg.OnScaleway() {
		list.Provider, list.Location = config.ProviderScaleway, cfg.ScalewayZone
	}
	return list
}

// nodePlaces reads where the nodes run. The price list is picked once, so an
// API server that is slow to answer is asked again.
func nodePlaces(client *kubernetes.Client) []config.Place {
	if client == nil {
		return nil
	}
	for try := 1; ; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), placesTimeout)
		places, err := client.NodePlaces(ctx)
		cancel()
		if err == nil {
			return places
		}
		if try == placesTries {
			log.Printf("Warning: where the nodes run is not known, so the price list is the one set, or the default: %v", err)
			return nil
		}
		time.Sleep(time.Second)
	}
}
