package api

import (
	"sync"
	"time"

	"github.com/karpenter-optimizer/internal/spotmarket"
)

// otherCapacityWait is how long the topology waits for prices that only serve
// to compare.
const otherCapacityWait = 5 * time.Second

// attachTopologyCost prices each topology node from the instance price
// cache, for the Topology Cost lens. A node keeps a nil CostPerHour when it
// has no instance type or no known price.
func attachTopologyCost(nodes []TopologyNode, price nodePrice) {
	price = cachedPricer(price)
	for i := range nodes {
		n := &nodes[i]
		if n.InstanceType == "" {
			continue
		}
		capacityType := pricedCapacityType(n.CapacityType)
		cost, source, ok := price(n.InstanceType, capacityType)
		if !ok {
			continue
		}
		n.CostPerHour = &cost
		n.CostSource = source
		n.PricedAs = capacityType
	}
}

// OtherCapacity is what a node would cost with the other capacity type. Same
// node, other price: it does not predict which type Karpenter would launch
// after a change.
type OtherCapacity struct {
	CapacityType string  `json:"capacityType"` // spot or on-demand
	CostPerHour  float64 `json:"costPerHour"`
	// CostSource says how sure the price is: "spot-estimate" is a fixed
	// discount on the on-demand price, not a market price.
	CostSource string `json:"costSource"`
	// Interruption is the risk that comes with Spot; nil for on-demand and
	// without a Spot market.
	Interruption *NodeInterruption `json:"interruption,omitempty"`
}

// otherCapacityType is empty for an unknown type and for reserved capacity,
// which is paid for differently.
func otherCapacityType(capacityType string) string {
	switch capacityType {
	case "spot":
		return "on-demand"
	case "on-demand":
		return "spot"
	}
	return ""
}

// otherCapacityPrices looks up what attachOtherCapacity needs, all at once, and
// returns the prices known after wait. The rest goes on in the background.
func otherCapacityPrices(nodes []TopologyNode, price nodePrice, wait time.Duration) nodePrice {
	type key struct{ instanceType, capacityType string }
	type result struct {
		cost   float64
		source string
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		asked = map[key]bool{}
		known = map[key]result{}
	)
	for _, n := range nodes {
		k := key{n.InstanceType, otherCapacityType(n.CapacityType)}
		if n.CostPerHour == nil || k.capacityType == "" || asked[k] {
			continue
		}
		asked[k] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			if cost, source, ok := price(k.instanceType, k.capacityType); ok {
				mu.Lock()
				known[k] = result{cost, source}
				mu.Unlock()
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
	}
	return func(instanceType, capacityType string) (float64, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		r, ok := known[key{instanceType, capacityType}]
		return r.cost, r.source, ok
	}
}

// attachOtherCapacity fills OtherCapacity on the nodes that have a price and a
// known capacity type.
func attachOtherCapacity(nodes []TopologyNode, price nodePrice, spot *spotmarket.Market) {
	for i := range nodes {
		n := &nodes[i]
		other := otherCapacityType(n.CapacityType)
		if n.CostPerHour == nil || other == "" {
			continue
		}
		cost, source, ok := price(n.InstanceType, other)
		if !ok {
			continue
		}
		n.OtherCapacity = &OtherCapacity{CapacityType: other, CostPerHour: cost, CostSource: source}
		if other == "spot" {
			n.OtherCapacity.Interruption = interruptionOf(spot, n.InstanceType)
		}
	}
}
