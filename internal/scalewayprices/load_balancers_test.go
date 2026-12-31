package scalewayprices

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadBalancerPrices(t *testing.T) {
	t.Parallel()
	item := func(name, zone, currency, unit string, nanos int) string {
		return fmt.Sprintf(`{"product":%q,"locality":{"zone":%q},"price":{"retail_price":{"currency_code":%q,"nanos":%d}},"unit_of_measure":{"unit":%q,"size":1}}`, name, zone, currency, nanos, unit)
	}
	items := strings.Join([]string{
		item("LB-S", "fr-par-2", "EUR", "node", 10000000),
		item("LB-S", "fr-par-1", "EUR", "node", 20000000),
		item("LB-S", "nl-ams-1", "EUR", "node", 1),
		item("LB-GP-M", "fr-par-2", "EUR", "node", 50000000),
		item("LB-GP-M", "fr-par-1", "USD", "node", 1),
		item("LB-GP-L", "fr-par-1", "EUR", "node", 0),
		item("Load Balancer IP", "fr-par-1", "EUR", "ip", 5000000),
	}, ",")
	var fail, empty atomic.Bool
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if fail.Load() || r.URL.Query().Get("product_types") != "load_balancer" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if empty.Load() {
			_, _ = fmt.Fprint(w, `{"products":[],"total_count":0}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"products":[%s],"total_count":7}`, items)
	}))
	defer srv.Close()
	c, _ := New("fr-par-1")
	c.url = srv.URL

	fail.Store(true)
	for range 2 {
		if _, err := c.LoadBalancerPrices(context.Background()); err == nil {
			t.Error("prices without an answer")
		}
	}
	if reads.Load() != 1 {
		t.Errorf("a failed read was tried %d times at once", reads.Load())
	}
	fail.Store(false)
	empty.Store(true)
	c.balancersRetry = time.Time{}
	if _, err := c.LoadBalancerPrices(context.Background()); err == nil {
		t.Error("prices from an empty list")
	}
	empty.Store(false)
	c.balancersRetry = time.Time{}
	want := map[string]float64{"LB-S": 0.02, "LB-GP-M": 0.05}
	if got, err := c.LoadBalancerPrices(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
	fail.Store(true)
	c.balancersAt = time.Now().Add(-2 * maxAge)
	if got, err := c.LoadBalancerPrices(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("old prices are not kept: %v, %v", got, err)
	}
}
