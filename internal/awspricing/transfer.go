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

// TransferPrices is the list price of a GB of traffic.
type TransferPrices struct {
	// Internet is of what is sent to the internet, at the first and most
	// expensive step.
	Internet float64 `json:"internet"`
	// Zone is of what goes to another zone, for each of the two sides.
	Zone float64 `json:"zone"`
	// NAT is of what goes through a NAT gateway, in or out. It comes with the
	// instance catalog: 0 while that is not loaded.
	NAT float64 `json:"nat,omitempty"`
}

var (
	internetUsage = regexp.MustCompile(`^([A-Z0-9]+-)?DataTransfer-Out-Bytes$`)
	natUsage      = regexp.MustCompile(`^([A-Z0-9]+-)?NatGateway-Bytes$`)
	zoneUsage     = regexp.MustCompile(`^([A-Z0-9]+-)?DataTransfer-Regional-Bytes$`)
)

const (
	transferIndexLimit = 64 << 20 // it is some 2 MB
	transferTimeout    = 30 * time.Second
)

type transferCache struct {
	mu      sync.Mutex // held while reading
	prices  *TransferPrices
	readAt  time.Time
	retryAt time.Time
	err     error
}

// TransferPrices reads what traffic costs in the region. The list is public and
// needs no key. After a failed read the old prices are kept.
func (c *Client) TransferPrices(context.Context) (*TransferPrices, error) {
	t := &c.transfer
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if (t.prices == nil || now.Sub(t.readAt) > catalogTTL) && !now.Before(t.retryAt) {
		// Not the caller's context: the read serves every caller.
		ctx, cancel := context.WithTimeout(context.Background(), transferTimeout)
		prices, err := c.readTransferPrices(ctx)
		cancel()
		if err != nil {
			t.err, t.retryAt = fmt.Errorf("traffic prices of %s: %w", c.region, err), now.Add(catalogRetryAfter)
			log.Printf("Warning: %v (trying again in %s)", t.err, catalogRetryAfter)
		} else {
			t.prices, t.readAt, t.err = prices, now, nil
		}
	}
	if t.prices == nil {
		return nil, t.err
	}
	prices := *t.prices
	if cat := c.loadedCatalog(); cat != nil {
		prices.NAT = cat.nat
	}
	return &prices, nil
}

func (c *Client) readTransferPrices(ctx context.Context) (*TransferPrices, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/offers/v1.0/aws/AWSDataTransfer/current/%s/index.json", c.baseURL, c.region), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.longHttpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the list answered HTTP %d", resp.StatusCode)
	}
	var index struct {
		Products map[string]struct {
			Attributes struct {
				UsageType    string `json:"usagetype"`
				TransferType string `json:"transferType"`
				From         string `json:"fromRegionCode"`
			} `json:"attributes"`
		} `json:"products"`
		Terms struct {
			OnDemand map[string]map[string]indexTerm `json:"OnDemand"`
		} `json:"terms"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, transferIndexLimit)).Decode(&index); err != nil {
		return nil, err
	}
	currency := PricingCurrencyForRegion(c.region)
	out := &TransferPrices{}
	for sku, p := range index.Products {
		var price *float64
		switch a := p.Attributes; {
		case a.From != "" && a.From != c.region:
			continue
		case a.TransferType == "AWS Outbound" && internetUsage.MatchString(a.UsageType):
			price = &out.Internet
		case a.TransferType == "IntraRegion" && zoneUsage.MatchString(a.UsageType):
			price = &out.Zone
		default:
			continue
		}
		for _, term := range index.Terms.OnDemand[sku] {
			for _, dim := range term.PriceDimensions {
				if v, err := strconv.ParseFloat(dim.PricePerUnit[currency], 64); err == nil {
					*price = max(*price, v)
				}
			}
		}
	}
	if out.Internet <= 0 {
		return nil, fmt.Errorf("traffic to the internet is not listed")
	}
	return out, nil
}
