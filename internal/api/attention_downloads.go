package api

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// downloadsGB is how much the pods that are gone of a namespace receive in
	// a day to be listed, and downloadsPods how many they are at least: one
	// large download is no loop.
	downloadsGB   = 100.0
	downloadsPods = 10
)

// errNetworkLoading means the traffic of the last day is still being read.
var errNetworkLoading = errors.New("still being read")

// recentNetwork is the traffic that Costs shows, which may be some minutes old.
func (s *Server) recentNetwork(ctx context.Context) (*NetworkCost, error) {
	r := s.costs.kept.old(time.Now(), costsCacheTTL, func() { _, _ = s.costReport(context.Background()) })
	if r == nil {
		var err error
		if r, err = s.costReport(ctx); err != nil {
			return nil, err
		}
	}
	if r.Network == nil {
		return nil, errNetworkLoading
	}
	return r.Network, nil
}

// downloadItems are the namespaces whose pods came and went all day and
// together received a lot, such as a scanner that starts over and over and
// downloads the same image each time. No running pod shows it.
func downloadItems(in attentionInput) []AttentionItem {
	if in.network == nil {
		return nil
	}
	var items []AttentionItem
	for _, r := range in.network.Receivers { // the most first
		if r.Name != goneName || r.GBPerDay < downloadsGB || r.Pods < downloadsPods {
			continue
		}
		item := AttentionItem{
			ID: "downloads/" + r.Namespace, Kind: "downloads", Severity: severitySaving, Basis: basisMeasured,
			Title: fmt.Sprintf("Pods that came and went in %s received %s GB in a day", r.Namespace, gbText(r.GBPerDay)),
			Evidence: []string{
				fmt.Sprintf("%s pods in the last 24 hours, up to %s GB each. A Job or a scanner that fails and starts again downloads the same each time.", whole(float64(r.Pods)), gbText(r.LargestGB)),
			},
			Action: "See who received it", Path: pathTo("/cluster/costs", "namespace", r.Namespace),
		}
		if p := in.network.Prices; p != nil && p.NAT > 0 && in.network.OutsidePerDay > 0 {
			// No more of it than what came from outside.
			item.worth = min(r.GBPerDay, in.network.OutsidePerDay) * daysPerMonth * p.NAT
			item.Evidence = append(item.Evidence, fmt.Sprintf("At least %s GB a day came from outside the cluster. If this is part of it and came through a NAT gateway, a month like that costs about %s%s.", gbText(in.network.OutsidePerDay), in.currency, whole(item.worth)))
		}
		items = append(items, item)
	}
	return items
}
