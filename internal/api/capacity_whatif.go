package api

import (
	"sort"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/spotmarket"
)

// CapacityWhatIf is what a NodePool's current nodes cost per hour as they
// are, all on Spot and all on-demand. Same nodes, other price: it does not
// predict which types Karpenter would launch after a change.
type CapacityWhatIf struct {
	SpotNodes     int                  `json:"spotNodes"`
	OnDemandNodes int                  `json:"onDemandNodes"`
	Current       CapacityCost         `json:"current"`
	AllSpot       CapacityCost         `json:"allSpot"`
	AllOnDemand   CapacityCost         `json:"allOnDemand"`
	ByType        []CapacityWhatIfType `json:"byType"`
}

// CapacityCost is an hourly total and the least certain price in it. PerHour
// is nil when any node cannot be priced: a partial sum would look like a
// saving.
type CapacityCost struct {
	PerHour *float64 `json:"perHour"`
	Source  string   `json:"source,omitempty"`
}

// CapacityWhatIfType is one instance type of the pool: prices per node.
type CapacityWhatIfType struct {
	InstanceType    string            `json:"instanceType"`
	SpotNodes       int               `json:"spotNodes"`
	OnDemandNodes   int               `json:"onDemandNodes"`
	SpotPerHour     *float64          `json:"spotPerHour"`
	OnDemandPerHour *float64          `json:"onDemandPerHour"`
	SpotSource      string            `json:"spotSource,omitempty"`
	Interruption    *NodeInterruption `json:"interruption,omitempty"`
}

func (c *CapacityCost) add(nodes int, perNode *float64, source string) {
	if nodes == 0 || c.PerHour == nil {
		return
	}
	if perNode == nil {
		*c = CapacityCost{}
		return
	}
	total := *c.PerHour + float64(nodes)*(*perNode)
	c.PerHour = &total
	c.Source = string(recommender.CombinePricingSources(recommender.PricingSource(c.Source), recommender.PricingSource(source)))
}

// capacityWhatIf prices the pool's nodes as Spot and as on-demand. nil when
// there is nothing to price (no nodes, or a node without an instance type).
func capacityWhatIf(nodes []kubernetes.NodeInfo, price nodePrice, spot *spotmarket.Market) *CapacityWhatIf {
	if len(nodes) == 0 || price == nil {
		return nil
	}
	byType := map[string]*CapacityWhatIfType{}
	out := &CapacityWhatIf{}
	for _, n := range nodes {
		if n.InstanceType == "" {
			return nil
		}
		t := byType[n.InstanceType]
		if t == nil {
			t = &CapacityWhatIfType{InstanceType: n.InstanceType}
			byType[n.InstanceType] = t
		}
		if n.CapacityType == "spot" {
			t.SpotNodes++
			out.SpotNodes++
		} else {
			t.OnDemandNodes++
			out.OnDemandNodes++
		}
	}
	out.Current.PerHour, out.AllSpot.PerHour, out.AllOnDemand.PerHour = new(float64), new(float64), new(float64)

	names := make([]string, 0, len(byType))
	for name := range byType {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t := byType[name]
		var onDemandSource string
		if cost, source, ok := price(name, "spot"); ok {
			t.SpotPerHour, t.SpotSource = &cost, source
		}
		if cost, source, ok := price(name, "on-demand"); ok {
			t.OnDemandPerHour, onDemandSource = &cost, source
		}
		t.Interruption = interruptionOf(spot, name)
		count := t.SpotNodes + t.OnDemandNodes
		out.Current.add(t.SpotNodes, t.SpotPerHour, t.SpotSource)
		out.Current.add(t.OnDemandNodes, t.OnDemandPerHour, onDemandSource)
		out.AllSpot.add(count, t.SpotPerHour, t.SpotSource)
		out.AllOnDemand.add(count, t.OnDemandPerHour, onDemandSource)
		out.ByType = append(out.ByType, *t)
	}
	return out
}

// nodePoolWithWhatIf is a NodePool as GET /nodepools returns it.
type nodePoolWithWhatIf struct {
	kubernetes.NodePoolInfo
	CapacityWhatIf *CapacityWhatIf `json:"capacityWhatIf,omitempty"`
}

func withWhatIf(pools []kubernetes.NodePoolInfo, price nodePrice, spot *spotmarket.Market) []nodePoolWithWhatIf {
	if price != nil {
		price = cachedPricer(price)
	}
	out := make([]nodePoolWithWhatIf, len(pools))
	for i, np := range pools {
		out[i] = nodePoolWithWhatIf{NodePoolInfo: np, CapacityWhatIf: capacityWhatIf(np.ActualNodes, price, spot)}
	}
	return out
}
