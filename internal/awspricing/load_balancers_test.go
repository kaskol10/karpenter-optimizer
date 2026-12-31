package awspricing

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadBalancerPrices(t *testing.T) {
	index := `{"products":{` + strings.Join([]string{
		product("NLB", "Load Balancer-Network", `"usagetype":"EU-LoadBalancerUsage"`),
		product("NLCU", "Load Balancer-Network", `"usagetype":"EU-LCUUsage"`),
		product("ALB", "Load Balancer-Application", `"usagetype":"LoadBalancerUsage"`),
		product("TS", "Load Balancer-Application", `"usagetype":"EU-TS-LoadBalancerUsage"`),
		product("OUT", "Load Balancer-Application", `"usagetype":"EU-Outposts-LoadBalancerUsage"`),
		product("CLB", "Load Balancer", `"usagetype":"EU-LoadBalancerUsage"`),
		product("GW", "Load Balancer-Gateway", `"usagetype":"EU-LoadBalancerUsage"`),
	}, ",") + `},"terms":{"OnDemand":{` + strings.Join([]string{
		term("NLB", "USD", "0.02"), term("NLCU", "USD", "9"), term("ALB", "USD", "0.03"), term("TS", "USD", "9"), term("OUT", "USD", "9"), term("CLB", "USD", "0.04"), term("GW", "USD", "9"),
	}, ",") + `}}}`
	reads, answer := 0, ""
	c := testCatalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		reads++
		if answer == "" || !strings.Contains(r.URL.Path, "/AWSELB/current/") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(answer))
	})
	for range 2 {
		if _, err := c.LoadBalancerPrices(context.Background()); err == nil {
			t.Error("prices without an answer")
		}
	}
	if reads != 1 {
		t.Errorf("a failed read was tried %d times at once", reads)
	}
	for _, bad := range []string{"{", "{}"} {
		answer, c.balancers.retryAt = bad, time.Time{}
		if _, err := c.LoadBalancerPrices(context.Background()); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	answer, c.balancers.retryAt = index, time.Time{}
	want := map[string]float64{"network": 0.02, "application": 0.03, "classic": 0.04}
	if got, err := c.LoadBalancerPrices(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
	answer, c.balancers.readAt = "", time.Now().Add(-2*catalogTTL)
	if got, err := c.LoadBalancerPrices(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("old prices are not kept: %v, %v", got, err)
	}
}
