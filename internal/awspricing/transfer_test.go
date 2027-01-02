package awspricing

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTransferPrices(t *testing.T) {
	item := func(sku, kind, usage string) string {
		return product(sku, "Data Transfer", `"transferType":"`+kind+`","usagetype":"`+usage+`"`)
	}
	index := `{"products":{` + strings.Join([]string{
		item("OUT", "AWS Outbound", "EU-DataTransfer-Out-Bytes"), item("FREE", "AWS Outbound", "Global-DataTransfer-Out-Bytes"),
		item("ZONE", "IntraRegion", "EU-DataTransfer-Regional-Bytes"), item("FAR", "InterRegion Outbound", "EU-USE1-AWS-Out-Bytes"),
	}, ",") + `},"terms":{"OnDemand":{` + strings.Join([]string{
		`"OUT":{"OUT.T":{"priceDimensions":{"a":{"pricePerUnit":{"USD":"0.05"}},"b":{"pricePerUnit":{"USD":"0.08"}}}}}`,
		term("FREE", "USD", "0"), term("ZONE", "USD", "0.02"), term("FAR", "USD", "9"),
	}, ",") + `}}}`
	reads, answer := 0, ""
	c := testCatalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		reads++
		if answer == "" || !strings.Contains(r.URL.Path, "/AWSDataTransfer/current/") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(answer))
	})
	for range 2 {
		if _, err := c.TransferPrices(context.Background()); err == nil {
			t.Error("prices without an answer")
		}
	}
	if reads != 1 {
		t.Errorf("a failed read was tried %d times at once", reads)
	}
	for _, bad := range []string{"{", "{}"} {
		answer, c.transfer.retryAt = bad, time.Time{}
		if _, err := c.TransferPrices(context.Background()); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	answer, c.transfer.retryAt = index, time.Time{}
	want := TransferPrices{Internet: 0.08, Zone: 0.02}
	if got, err := c.TransferPrices(context.Background()); err != nil || *got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	c.catalog, want.NAT = &instanceCatalog{nat: 0.05}, 0.05
	if got, err := c.TransferPrices(context.Background()); err != nil || *got != want {
		t.Errorf("with the catalog: %+v, %v", got, err)
	}
	answer, c.transfer.readAt = "", time.Now().Add(-2*catalogTTL)
	if got, err := c.TransferPrices(context.Background()); err != nil || *got != want {
		t.Errorf("old prices are not kept: %+v, %v", got, err)
	}
}
