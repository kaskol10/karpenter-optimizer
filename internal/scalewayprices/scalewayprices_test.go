package scalewayprices

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/awspricing"
)

func item(name, offerID, zone, unit string, nanos int, hardware string) string {
	return fmt.Sprintf(`{"product_category":"Instance","product":%q,"locality":{"zone":%q},
	"price":{"retail_price":{"currency_code":"EUR","units":0,"nanos":%d}},"unit_of_measure":{"unit":%q,"size":1},
	"properties":{"hardware":{%s},"instance":{"offer_id":%q}}}`, name, zone, nanos, unit, hardware, offerID)
}

const (
	small = `"cpu":{"arch":"x64","virtual":{"count":2}},"ram":{"size":8589934592}`
	gpu   = `"cpu":{"arch":"x64","virtual":{"count":32}},"ram":{"size":257698037760},"gpu":{"count":2}`
)

var items = []string{
	item("POP2-2C-8G", "POP2-2C-8G", "fr-par-1", "hour", 73500000, small),
	item("POP2-2C-8G", "POP2-2C-8G", "fr-par-3", "hour", 110300000, small),
	item("POP2-2C-8G", "POP2-2C-8G", "nl-ams-1", "hour", 1000, small),
	item("H100-SXM-2-80G", "H100-SXM-2-80G", "fr-par-2", "minute", 110330000, gpu),
	item("ONLY-3", "ONLY-3", "fr-par-3", "hour", 5000000, small),
	item("VC1-L", "VC1L", "fr-par-1", "hour", 20000000, ""),
	item("FREE", "FREE", "fr-par-1", "hour", 0, ""),
	`{"product_category":"Block Storage","product":"DISK","locality":{"zone":"fr-par-1"}}`,
}

// catalog serves the items two to a page.
func catalog(t *testing.T, zone string, reads *atomic.Int32, fail *atomic.Bool) *Catalog {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail != nil && fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var page int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		if page == 1 && reads != nil {
			reads.Add(1)
		}
		from := min((page-1)*2, len(items))
		_, _ = fmt.Fprintf(w, `{"products":[%s],"total_count":%d}`, strings.Join(items[from:min(from+2, len(items))], ","), len(items))
	}))
	t.Cleanup(srv.Close)
	c, err := New(zone)
	if err != nil {
		t.Fatal(err)
	}
	c.url = srv.URL
	return c
}

func TestPrices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		zone, instanceType string
		want               float64
	}{
		{"fr-par-1", "POP2-2C-8G", 0.0735},
		{"fr-par-1", "pop2-2c-8g", 0.0735},
		{"fr-par-3", "POP2-2C-8G", 0.1103},     // the zone's own price
		{"fr-par-2", "POP2-2C-8G", 0.0735},     // not in the zone: the region's lowest
		{"fr-par-1", "H100-SXM-2-80G", 6.6198}, // per minute, and only in fr-par-2
		{"fr-par-1", "VC1L", 0.02},             // by its ID
		{"fr-par-1", "VC1-L", 0.02},            // by its name
	} {
		got, err := catalog(t, tc.zone, nil, nil).GetProductPrice(context.Background(), tc.instanceType, "spot")
		if err != nil || math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s in %s = %v, %v; want %v", tc.instanceType, tc.zone, got, err, tc.want)
		}
	}
	c := catalog(t, "fr-par-1", nil, nil)
	for _, unpriced := range []string{"FREE", "DISK", "m5.large", ""} {
		if _, err := c.GetProductPrice(context.Background(), unpriced, "on-demand"); !errors.Is(err, awspricing.ErrNoPricingFound) {
			t.Errorf("%q: %v, want ErrNoPricingFound", unpriced, err)
		}
	}
}

func TestInstanceSpec(t *testing.T) {
	t.Parallel()
	c := catalog(t, "fr-par-2", nil, nil)
	spec, ok := c.InstanceSpec("H100-SXM-2-80G")
	if !ok || spec.VCPU != 32 || spec.MemoryGiB != 240 || !spec.HasGPU || spec.Architecture != "amd64" {
		t.Errorf("spec = %+v, %v", spec, ok)
	}
	if _, ok := c.InstanceSpec("VC1-L"); ok {
		t.Error("a type listed without its size has no spec")
	}
}

func TestReadOnceAndKeptAfterAFailure(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	var fail atomic.Bool
	c := catalog(t, "fr-par-1", &reads, &fail)
	price := func() error {
		_, err := c.GetProductPrice(context.Background(), "POP2-2C-8G", "on-demand")
		return err
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); _ = price() }()
	}
	wg.Wait()
	if reads.Load() != 1 {
		t.Errorf("%d reads, want 1", reads.Load())
	}
	fail.Store(true)
	c.loadedAt = time.Now().Add(-2 * maxAge)
	if err := price(); err != nil {
		t.Errorf("old prices were dropped: %v", err)
	}
}

func TestFailedReadIsNotRepeatedAtOnce(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	c := catalog(t, "fr-par-1", &reads, &fail)
	if _, err := c.GetProductPrice(context.Background(), "POP2-2C-8G", ""); err == nil || errors.Is(err, awspricing.ErrNoPricingFound) {
		t.Errorf("err = %v, want a read error", err)
	}
	fail.Store(false)
	if _, err := c.GetProductPrice(context.Background(), "POP2-2C-8G", ""); err == nil || reads.Load() != 0 {
		t.Error("it was read again before the wait was over")
	}
	c.retryAt = time.Time{}
	if _, err := c.GetProductPrice(context.Background(), "POP2-2C-8G", ""); err != nil {
		t.Error(err)
	}
}

func TestZoneIsChecked(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"", "fr-par", "eu-west-1a", "fr-par-1&x=1"} {
		if _, err := New(zone); err == nil {
			t.Errorf("%q was accepted", zone)
		}
	}
}

func TestVolumePrices(t *testing.T) {
	t.Parallel()
	disk := func(kind, zone, currency string, nanos int) string {
		return fmt.Sprintf(`{"sku":"/storage/block/%s/%s","locality":{"zone":%q},"price":{"retail_price":{"currency_code":%q,"nanos":%d}},"unit_of_measure":{"unit":"gigabyte","size":1}}`, kind, zone, zone, currency, nanos)
	}
	disks := []string{
		disk("volume-low-latency-5k", "fr-par-2", "EUR", 90000),
		disk("volume-low-latency-5k", "fr-par-1", "EUR", 100000),
		disk("volume-low-latency-5k", "nl-ams-1", "EUR", 1),
		disk("volume-low-latency-15k", "fr-par-3", "EUR", 300000),
		disk("volume-low-latency-15k", "fr-par-2", "EUR", 200000),
		disk("volume-low-latency-15k", "fr-par-1", "USD", 1),
		disk("snapshot", "fr-par-1", "EUR", 50000),
	}
	var fail atomic.Bool
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if fail.Load() || r.URL.Query().Get("product_types") != "block_storage" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = fmt.Fprintf(w, `{"products":[%s],"total_count":%d}`, strings.Join(disks, ","), len(disks))
	}))
	defer srv.Close()
	c, _ := New("fr-par-1")
	c.url = srv.URL

	fail.Store(true)
	for range 2 {
		if _, err := c.VolumePrices(context.Background()); err == nil {
			t.Error("prices without an answer")
		}
	}
	if reads.Load() != 1 {
		t.Errorf("a failed read was tried %d times at once", reads.Load())
	}
	fail.Store(false)
	c.volumesRetry = time.Time{}
	got, err := c.VolumePrices(context.Background())
	// Per decimal GB and hour, to a GiB and a month.
	month := 730 * 1.073741824
	if err != nil || len(got) != 2 || math.Abs(got["sbs-5k"]-0.0001*month) > 1e-9 || math.Abs(got["sbs-15k"]-0.0002*month) > 1e-9 {
		t.Errorf("prices = %v, %v", got, err)
	}
	fail.Store(true)
	c.volumesAt = time.Now().Add(-2 * maxAge)
	if got, err := c.VolumePrices(context.Background()); err != nil || len(got) != 2 {
		t.Errorf("old prices are not kept: %v, %v", got, err)
	}
}
