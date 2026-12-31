package api

import (
	"slices"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

// oneBalancer is a load balancer of the cloud, whole: Ingresses that share an
// ALB are one.
type oneBalancer struct {
	names    []string // namespace/name of what asked for it
	perMonth float64
	empty    bool
	web      bool
	ingress  bool
	internal bool
}

// balancerSavings is the load balancers that no pod is behind, and those that
// could be one. One without a price is left out.
func balancerSavings(list []LoadBalancerCost) []Saving {
	var all []*oneBalancer
	byAddress := map[string]*oneBalancer{}
	for _, c := range list {
		if c.CostPerMonth == nil {
			continue
		}
		b := byAddress[c.Address]
		if b == nil || c.Address == "" {
			b = &oneBalancer{empty: true, web: true, ingress: c.Type == kubernetes.BalancerApplication, internal: c.Internal}
			byAddress[c.Address] = b
			all = append(all, b)
		}
		b.names = append(b.names, c.Namespace+"/"+c.Name)
		b.perMonth += *c.CostPerMonth
		b.empty = b.empty && c.Empty
		b.web = b.web && c.Web
	}
	var out []Saving
	if x, ok := emptyBalancers(all); ok {
		out = append(out, x)
	}
	for _, ingress := range []bool{true, false} {
		for _, internal := range []bool{false, true} {
			var same []*oneBalancer
			for _, b := range all {
				if !b.empty && b.web && b.ingress == ingress && b.internal == internal {
					same = append(same, b)
				}
			}
			if len(same) > 1 {
				out = append(out, sharedBalancers(same, ingress, internal))
			}
		}
	}
	return out
}

func emptyBalancers(all []*oneBalancer) (Saving, bool) {
	x := Saving{Kind: "empty-balancers", Action: "See the load balancers", Path: "/cluster/costs"}
	n, named := 0, []string{}
	for _, b := range all {
		if b.empty {
			n++
			x.PerMonth += b.perMonth
			named = append(named, b.names...)
		}
	}
	x.Title = have(n, "load balancer") + " no pod behind " + map[bool]string{true: "it", false: "them"}[n == 1]
	x.How = "Delete the Service or Ingress that asked for it, if nobody needs it: " + names(named) + "."
	x.Mind = []string{"A workload that is scaled to zero looks the same.", "A new load balancer has another address: names in DNS would have to follow."}
	return x, n > 0
}

// sharedBalancers is what is left to save when the most expensive one stays.
func sharedBalancers(same []*oneBalancer, ingress, internal bool) Saving {
	sum, most, named := 0.0, 0.0, []string{}
	for _, b := range same {
		sum, most = sum+b.perMonth, max(most, b.perMonth)
		named = append(named, b.names[0])
	}
	slices.Sort(named)
	reach := "public"
	if internal {
		reach = "internal"
	}
	x := Saving{Kind: "shared-balancers", PerMonth: sum - most, UpTo: true, Action: "See the load balancers", Path: "/cluster/costs"}
	x.Mind = []string{"Asked for by " + names(named) + "."}
	if ingress {
		x.Title = count(len(same), reach+" ALB") + " of Ingresses could be one"
		x.How = "Give the Ingresses the same alb.ingress.kubernetes.io/group.name: they then share one ALB."
		x.Mind = append(x.Mind,
			"Who can change one Ingress of a group can change the rules of the others: only group what trusts each other.",
			"An ALB takes 100 rules and 25 more certificates, unless AWS raises it.")
	} else {
		x.Title = count(len(same), reach+" load balancer") + " for web ports could be one"
		x.How = "Put the apps behind one gateway or ingress controller, and let only that ask for a load balancer."
		x.Mind = append(x.Mind, "They may be apart on purpose: another way to end TLS, other rules for who gets in, or a part that must not fail with the rest.")
	}
	x.Mind = append(x.Mind, "The one that stays carries the traffic of all: what is charged for traffic does not go away.")
	return x
}
