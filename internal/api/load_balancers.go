package api

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

// LoadBalancerCost is a load balancer of the cloud that a Service or Ingress
// asked for, at its price per hour. What it charges for traffic is not in it.
type LoadBalancerCost struct {
	kubernetes.LoadBalancer
	// CostPerMonth is the part of this Service or Ingress; nil without a price.
	CostPerMonth *float64 `json:"costPerMonth"`
}

// loadBalancers is what the cluster has and the price of an hour by type. err
// is a failure that may be over at the next try: the costs are then not
// complete. What stays missing is in notes.
func (s *Server) loadBalancers(ctx context.Context) (list []kubernetes.LoadBalancer, prices map[string]float64, notes []string, err error) {
	l, err := s.k8sClient.ListLoadBalancers(ctx)
	if err != nil {
		return nil, nil, []string{"Load balancers are not counted, they could not be read: " + err.Error()}, err
	}
	switch {
	case l.ServicesHidden:
		return nil, nil, []string{"Load balancers are not counted: the service account may not list Services. The Helm chart gives it the permission."}, nil
	case l.IngressesHidden:
		notes = append(notes, "Load balancers of Ingresses are not counted: the service account may not list Ingresses. The Helm chart gives it the permission.")
	}
	if len(l.Items) == 0 || s.recommender == nil {
		return l.Items, nil, notes, nil
	}
	prices, err = s.recommender.LoadBalancerPrices(ctx)
	if errors.Is(err, recommender.ErrNoLoadBalancerPrices) {
		return l.Items, nil, notes, nil
	}
	if err != nil {
		notes = append(notes, "The prices of load balancers could not be read: "+err.Error())
	}
	return l.Items, prices, notes, err
}

// addLoadBalancers adds them to the report, to the namespace that asked for
// each. Ingresses that share one pay the same part.
func addLoadBalancers(r *CostReport, list []kubernetes.LoadBalancer, prices map[string]float64) {
	unpriced := 0
	for _, b := range list {
		c := LoadBalancerCost{LoadBalancer: b}
		if price := prices[b.Type]; price > 0 && b.Type != "" && b.SharedBy > 0 {
			cost := price * hoursPerMonth / float64(b.SharedBy)
			c.CostPerMonth = &cost
			r.addPrice(priceBalancer, b.Type, price, 1/float64(b.SharedBy))
			ns := r.namespace(b.Namespace)
			ns.LoadBalancers++
			ns.LoadBalancersPerMonth += cost
			r.LoadBalancersPerMonth += cost
		} else {
			unpriced++
		}
		r.LoadBalancers = append(r.LoadBalancers, c)
	}
	if r.balancersUnknown = unpriced > 0; unpriced > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s no known price and %s left out.", have(unpriced, "load balancer"), isAre(unpriced)))
	}
	r.grow(r.LoadBalancersPerMonth)
	r.sortNamespaces()
}

// namespace is that of the report, a new one when it held nothing.
func (r *CostReport) namespace(name string) *NamespaceCost {
	for i := range r.Namespaces {
		if r.Namespaces[i].Name == name {
			return &r.Namespaces[i]
		}
	}
	r.Namespaces = append(r.Namespaces, NamespaceCost{Name: name, Workloads: []WorkloadCost{}})
	return &r.Namespaces[len(r.Namespaces)-1]
}

// grow adds what the namespaces already got to the whole.
func (r *CostReport) grow(perMonth float64) {
	r.CostPerMonth += perMonth
	if r.SpotGuess != nil {
		r.SpotGuess.LowPerMonth += perMonth
		r.SpotGuess.HighPerMonth += perMonth
	}
}

// sortNamespaces puts those that hold the most first.
func (r *CostReport) sortNamespaces() {
	sort.SliceStable(r.Namespaces, func(i, j int) bool { return r.Namespaces[i].total() > r.Namespaces[j].total() })
}

// total is everything the namespace holds.
func (n *NamespaceCost) total() float64 {
	return n.CostPerMonth + n.UnusedVolumesPerMonth + n.LoadBalancersPerMonth + n.InternetPerMonth
}
