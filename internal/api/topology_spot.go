package api

import (
	"time"

	"github.com/karpenter-optimizer/internal/spotmarket"
)

// NodeInterruption is how often AWS reclaimed a node's instance type over the
// last month, region-wide. It says how risky the type is, not that this node
// is about to go.
type NodeInterruption struct {
	Band     int    `json:"band"`  // 0 (<5%) to 4 (>20%)
	Label    string `json:"label"` // "5-10%"
	Change7d *int   `json:"change7d,omitempty"`
}

// interruptionOf is an instance type's rate, or nil when it is not known.
func interruptionOf(m *spotmarket.Market, instanceType string) *NodeInterruption {
	offer, ok := m.Lookup(instanceType)
	if !ok || offer.BandLabel() == "" {
		return nil
	}
	return &NodeInterruption{Band: offer.Band, Label: offer.BandLabel(), Change7d: offer.BandChange7d}
}

// SpotMarketInfo says where the interruption rates and Spot prices come from.
type SpotMarketInfo struct {
	Source string `json:"source"`
	AsOf   string `json:"asOf"` // of the prices
	// InterruptionAsOf is when AWS published the interruption rates. Empty
	// when they are too old to use, so no rate is given.
	InterruptionAsOf string `json:"interruptionAsOf,omitempty"`
}

// attachTopologyInterruption fills Interruption on the Spot nodes. It returns
// nil, and changes nothing, without a Spot market or usable data.
func (s *Server) attachTopologyInterruption(nodes []TopologyNode) *SpotMarketInfo {
	for i := range nodes {
		n := &nodes[i]
		if n.CapacityType != "spot" {
			continue
		}
		n.Interruption = interruptionOf(s.spotMarket, n.InstanceType)
	}
	return s.spotMarketInfo()
}

// spotMarketInfo is nil without a Spot market or usable data.
func (s *Server) spotMarketInfo() *SpotMarketInfo {
	asOf := s.spotMarket.AsOf()
	if asOf.IsZero() {
		return nil
	}
	info := &SpotMarketInfo{Source: s.spotMarket.Source(), AsOf: asOf.UTC().Format(time.RFC3339)}
	if bands := s.spotMarket.BandsAsOf(); !bands.IsZero() {
		info.InterruptionAsOf = bands.UTC().Format(time.RFC3339)
	}
	return info
}
