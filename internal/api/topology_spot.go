package api

import "time"

// NodeInterruption is how often AWS reclaimed a node's instance type over the
// last month, region-wide. It says how risky the type is, not that this node
// is about to go.
type NodeInterruption struct {
	Band     int    `json:"band"`  // 0 (<5%) to 4 (>20%)
	Label    string `json:"label"` // "5-10%"
	Change7d *int   `json:"change7d,omitempty"`
}

// SpotMarketInfo says where the interruption rates and Spot prices come from.
type SpotMarketInfo struct {
	Source string `json:"source"`
	AsOf   string `json:"asOf"`
}

// attachTopologyInterruption fills Interruption on the Spot nodes. It returns
// nil, and changes nothing, without a Spot market or usable data.
func (s *Server) attachTopologyInterruption(nodes []TopologyNode) *SpotMarketInfo {
	for i := range nodes {
		n := &nodes[i]
		if n.CapacityType != "spot" {
			continue
		}
		if offer, ok := s.spotMarket.Lookup(n.InstanceType); ok && offer.BandLabel() != "" {
			n.Interruption = &NodeInterruption{Band: offer.Band, Label: offer.BandLabel(), Change7d: offer.BandChange7d}
		}
	}
	asOf := s.spotMarket.AsOf()
	if asOf.IsZero() {
		return nil
	}
	return &SpotMarketInfo{Source: s.spotMarket.Source(), AsOf: asOf.UTC().Format(time.RFC3339)}
}
