package recommender

import (
	"fmt"

	"sigs.k8s.io/yaml"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

// NodePoolPatch is a recommendation as the change to make in the NodePool:
// the same block before and after, ready to compare or copy.
type NodePoolPatch struct {
	Path   string `json:"path"` // where the block is in the NodePool
	Before string `json:"before"`
	After  string `json:"after"`
}

// nodePoolPatch limits the NodePool to the given types. It keeps every other
// requirement, as the types already pass them. nil when the NodePool's
// requirements could not be read.
func nodePoolPatch(np kubernetes.NodePoolInfo, types []string) *NodePoolPatch {
	if np.RequirementsPath == "" || len(types) == 0 {
		return nil
	}
	after := make([]interface{}, 0, len(np.RawRequirements)+1)
	for _, req := range np.RawRequirements {
		if m, ok := req.(map[string]interface{}); ok {
			if key, _ := m["key"].(string); key == instanceTypeLabel {
				continue
			}
		}
		after = append(after, req)
	}
	after = append(after, map[string]interface{}{"key": instanceTypeLabel, "operator": "In", "values": types})

	beforeYAML, err := requirementsYAML(np.RawRequirements)
	if err != nil {
		return nil
	}
	afterYAML, err := requirementsYAML(after)
	if err != nil {
		return nil
	}
	return &NodePoolPatch{Path: np.RequirementsPath, Before: beforeYAML, After: afterYAML}
}

func requirementsYAML(reqs []interface{}) (string, error) {
	if reqs == nil {
		reqs = []interface{}{}
	}
	out, err := yaml.Marshal(map[string]interface{}{"requirements": reqs})
	return string(out), err
}

// Risk levels of a recommendation.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Each node carrying more than this share of a pool makes losing one felt.
const bigNodeShare = 0.34

// fewSpotTypes is how many Spot types leave Karpenter little choice when AWS
// takes one back.
const fewSpotTypes = 5

// riskOf says what could go wrong with a recommendation, worst first. band is
// the Spot interruption band of the recommended type, -1 when it is not known
// or no node is on Spot.
func riskOf(rec NodePoolCapacityRecommendation, band int) (string, []string) {
	level := RiskLow
	var reasons []string
	raise := func(to, reason string) {
		if to == RiskHigh || level == RiskLow {
			level = to
		}
		reasons = append(reasons, reason)
	}
	switch {
	case band >= 3:
		raise(RiskHigh, fmt.Sprintf("AWS took back %s of this Spot type last month.", rec.Interruption))
	case band >= 1:
		raise(RiskMedium, fmt.Sprintf("AWS took back %s of this Spot type last month.", rec.Interruption))
	case band < 0 && rec.CapacityType != "on-demand":
		raise(RiskMedium, "How often AWS takes this Spot type back is not known.")
	}
	if n := rec.RecommendedNodes; n > 0 && n < rec.CurrentNodes {
		if share := 1 / float64(n); share >= bigNodeShare {
			raise(RiskMedium, fmt.Sprintf("Fewer nodes: losing one takes %.0f%% of the pool, now %.0f%%.", share*100, 100/float64(rec.CurrentNodes)))
		}
	}
	if n := 1 + len(rec.AlternativeInstanceTypes); rec.CapacityType != "on-demand" && n < fewSpotTypes {
		raise(RiskMedium, fmt.Sprintf("Spot types to choose from: %d. If AWS runs out of them, pods wait.", n))
	}
	switch rec.PricingSource {
	case PricingSourceAWSPricingAPI, PricingSourceScaleway, PricingSourceSpotMarket:
	default:
		raise(RiskMedium, "Some of the prices are estimates, so the saving is too.")
	}
	return level, reasons
}
