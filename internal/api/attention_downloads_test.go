package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/awspricing"
)

func TestDownloadItems(t *testing.T) {
	gone := func(namespace string, gb float64, pods int) NetworkSender {
		return NetworkSender{Namespace: namespace, Name: goneName, GBPerDay: gb, pods: pods, largestGB: 1.8}
	}
	in := attentionInput{currency: "$", network: &NetworkCost{
		OutsidePerDay: 200, Prices: &awspricing.TransferPrices{NAT: 0.05},
		Receivers: []NetworkSender{{Namespace: "shop", Name: "web", GBPerDay: 900}}, // still runs: Costs has it
		gone: []NetworkSender{
			gone("scan", 200, 700), gone("backup", 150, 2), gone("batch", 99, 500),
			{Namespace: "scan", Name: "scan-5c", GBPerDay: 100, pods: 500, largestGB: 0.2},
		},
	}}
	items := downloadItems(in)
	if len(items) != 1 || items[0].Title != "Pods that came and went in scan received 300 GB in a day" || items[0].Path != "/cluster/costs?namespace=scan" || items[0].CostPerHour != 0 {
		t.Fatalf("items %+v", items)
	}
	// 200 GB came from outside, so not all 300 did.
	wantAll(t, strings.Join(items[0].Evidence, " "), "1,200 pods in the last 24 hours, up to 1.8 GB each", "Still starting new ones: scan-5c (500 pods, 100 GB).", "At least 200 GB a day came from outside", "about $304")

	in.network.MissedHours = 4
	wantAll(t, strings.Join(downloadItems(in)[0].Evidence, " "), "It was more: 4 of the 24 hours")
	in.network.MissedHours, in.network.Prices = 0, nil
	if items = downloadItems(in); len(items) != 1 || len(items[0].Evidence) != 2 {
		t.Errorf("without a price: %+v", items)
	}
	if items := downloadItems(attentionInput{}); items != nil {
		t.Errorf("without traffic: %+v", items)
	}
}

// What it may cost ranks it among the savings.
func TestDownloadsAreRankedByWhatTheyMayCost(t *testing.T) {
	in := attentionInput{now: time.Now(), currency: "$", network: &NetworkCost{
		OutsidePerDay: 900, Prices: &awspricing.TransferPrices{NAT: 0.05},
		gone: []NetworkSender{{Namespace: "ci", Name: goneName, GBPerDay: 200, pods: 50}, {Namespace: "scan", Name: goneName, GBPerDay: 300, pods: 50}},
	}}
	items := buildAttention(in)
	if len(items) != 2 || items[0].ID != "downloads/scan" || items[0].worth <= items[1].worth {
		t.Errorf("items %+v", items)
	}
}

func TestRecentNetwork(t *testing.T) {
	s := &Server{}
	s.costs.last, s.costs.at = &CostReport{}, time.Now()
	if _, err := s.recentNetwork(context.Background()); !errors.Is(err, errNetworkLoading) {
		t.Errorf("before the first reading: %v", err)
	}
	s.costs.last = &CostReport{Network: &NetworkCost{GBPerDay: 1}}
	if n, err := s.recentNetwork(context.Background()); err != nil || n.GBPerDay != 1 {
		t.Errorf("%+v, %v", n, err)
	}
}
