package api

import (
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestBalancerSavings(t *testing.T) {
	cost := func(name, address, kind string, perMonth float64, change func(*LoadBalancerCost)) LoadBalancerCost {
		c := LoadBalancerCost{LoadBalancer: kubernetes.LoadBalancer{Namespace: "shop", Name: name, Address: address, Type: kind, Web: true}, CostPerMonth: &perMonth}
		if change != nil {
			change(&c)
		}
		return c
	}
	alb, nlb := kubernetes.BalancerApplication, kubernetes.BalancerNetwork
	empty := func(c *LoadBalancerCost) { c.Empty = true }
	internal := func(c *LoadBalancerCost) { c.Internal = true }
	got := balancerSavings([]LoadBalancerCost{
		cost("web", "a", alb, 9, nil), cost("api", "a", alb, 9, empty), // one ALB, in use
		cost("search", "b", alb, 18, nil), cost("cart", "c", alb, 18, nil),
		cost("admin", "d", alb, 18, internal), // the only internal one
		cost("old", "e", alb, 9, empty), cost("older", "e", alb, 9, empty),
		cost("gateway", "f", nlb, 20, nil), cost("login", "g", nlb, 30, nil),
		cost("db", "h", nlb, 20, func(c *LoadBalancerCost) { c.Web = false }),
		cost("no-price", "i", nlb, 0, func(c *LoadBalancerCost) { c.CostPerMonth = nil }),
	})
	want := []struct {
		kind, title, says string
		month             float64
		upTo              bool
	}{
		{"empty-balancers", "1 load balancer has no pod behind it", "shop/old, shop/older", 18, false},
		{"shared-balancers", "3 public ALBs of Ingresses could be one", "shop/cart, shop/search, shop/web", 36, true},
		{"shared-balancers", "2 public load balancers for web ports could be one", "shop/gateway, shop/login", 20, true},
	}
	if len(got) != len(want) {
		t.Fatalf("%d savings: %+v", len(got), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.kind || g.Title != w.title || !near(g.PerMonth, w.month) || g.UpTo != w.upTo || !strings.Contains(g.How+strings.Join(g.Mind, " "), w.says) || g.Path == "" {
			t.Errorf("%d: %+v, want %+v", i, g, w)
		}
	}
	if got := listSavings(savingsInput{costs: &CostReport{LoadBalancers: []LoadBalancerCost{cost("web", "a", nlb, 20, nil), cost("api", "b", nlb, 20, internal)}}}); len(got) != 0 {
		t.Errorf("a public and an internal one are no saving: %+v", got)
	}
}
