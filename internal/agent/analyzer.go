package agent

import (
	"context"
	"fmt"
	"math"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

// Analyzer analyzes NodePool state and identifies optimization opportunities
type Analyzer struct {
	recommender *recommender.Recommender
	k8sClient   *kubernetes.Client
}

// NewAnalyzer creates a new analyzer
func NewAnalyzer(rec *recommender.Recommender, k8sClient *kubernetes.Client) *Analyzer {
	return &Analyzer{
		recommender: rec,
		k8sClient:   k8sClient,
	}
}

// AnalyzeNodePool analyzes a NodePool and returns analysis results
func (a *Analyzer) AnalyzeNodePool(ctx context.Context, np kubernetes.NodePoolInfo) (*AnalysisResult, error) {
	np.ActualNodes = kubernetes.StayingNodes(np.ActualNodes)

	// Calculate current state
	state := a.calculateNodePoolState(ctx, np)

	// Identify optimization opportunities
	opportunities := a.identifyOpportunities(ctx, np, state)

	// Analyze pricing trends
	pricingTrends := a.analyzePricingTrends(ctx, state.InstanceTypes)

	// Assess risks
	riskFactors := a.assessRisks(np, state)

	// Calculate confidence
	confidence := a.calculateConfidence(state, opportunities, riskFactors)

	return &AnalysisResult{
		NodePoolState:             state,
		OptimizationOpportunities: opportunities,
		PricingTrends:             pricingTrends,
		RiskFactors:               riskFactors,
		Confidence:                confidence,
	}, nil
}

// calculateNodePoolState calculates the current state of a NodePool
func (a *Analyzer) calculateNodePoolState(ctx context.Context, np kubernetes.NodePoolInfo) *NodePoolState {
	state := &NodePoolState{
		Name:          np.Name,
		CurrentNodes:  len(np.ActualNodes),
		InstanceTypes: make([]string, 0),
	}

	var totalCPUUsed, totalCPUCapacity, totalMemoryUsed, totalMemoryCapacity float64
	var spotNodes, onDemandNodes int
	var totalCost float64

	instanceTypeSet := make(map[string]bool)

	for _, node := range np.ActualNodes {
		// Calculate CPU/Memory utilization
		if node.CPUUsage != nil {
			totalCPUUsed += node.CPUUsage.Used
			totalCPUCapacity += node.CPUUsage.Allocatable
		}
		if node.MemoryUsage != nil {
			totalMemoryUsed += node.MemoryUsage.Used
			totalMemoryCapacity += node.MemoryUsage.Allocatable
		}

		// Track instance types
		if node.InstanceType != "" && !instanceTypeSet[node.InstanceType] {
			state.InstanceTypes = append(state.InstanceTypes, node.InstanceType)
			instanceTypeSet[node.InstanceType] = true
		}

		// Count capacity types
		capacityType := node.CapacityType
		if capacityType == "" {
			capacityType = np.CapacityType
		}
		if capacityType == "spot" {
			spotNodes++
		} else {
			onDemandNodes++
		}

		// Calculate cost
		if node.InstanceType != "" {
			if capacityType == "" {
				capacityType = "on-demand"
			}
			nodeCost := a.recommender.EstimateCost(ctx, []string{node.InstanceType}, capacityType, 1)
			totalCost += nodeCost
		}
	}

	state.CurrentCost = totalCost

	// Calculate utilization percentages
	if totalCPUCapacity > 0 {
		state.CPUUtilization = (totalCPUUsed / totalCPUCapacity) * 100
	}
	if totalMemoryCapacity > 0 {
		state.MemoryUtilization = (totalMemoryUsed / totalMemoryCapacity) * 100
	}

	// Determine capacity type
	totalNodes := spotNodes + onDemandNodes
	if totalNodes > 0 {
		state.SpotRatio = float64(spotNodes) / float64(totalNodes) * 100
		if spotNodes == totalNodes {
			state.CapacityType = "spot"
		} else if onDemandNodes == totalNodes {
			state.CapacityType = "on-demand"
		} else {
			state.CapacityType = "mixed"
		}
	} else {
		state.CapacityType = np.CapacityType
		if state.CapacityType == "" {
			state.CapacityType = "on-demand"
		}
	}

	return state
}

// identifyOpportunities identifies optimization opportunities
func (a *Analyzer) identifyOpportunities(ctx context.Context, np kubernetes.NodePoolInfo, state *NodePoolState) []OptimizationOpportunity {
	var opportunities []OptimizationOpportunity

	// Opportunity 1: Spot conversion (if using on-demand)
	if state.CapacityType == "on-demand" || (state.CapacityType == "mixed" && state.SpotRatio < 50) {
		potentialSavings := state.CurrentCost - a.allSpotCost(ctx, np)
		if potentialSavings > 0 {
			opportunities = append(opportunities, OptimizationOpportunity{
				Type:             "spot-conversion",
				Description:      fmt.Sprintf("Convert to spot instances could save %.2f/hr", potentialSavings),
				PotentialSavings: potentialSavings,
				RiskLevel:        "medium", // Spot can be interrupted
				Confidence:       0.8,
			})
		}
	}

	// Opportunity 2: Right-sizing (if over-provisioned)
	if state.CPUUtilization < 30 || state.MemoryUtilization < 30 {
		avgUtilization := (state.CPUUtilization + state.MemoryUtilization) / 2
		if avgUtilization < 30 {
			// The saving is worked out by the recommender, not guessed here.
			opportunities = append(opportunities, OptimizationOpportunity{
				Type: "right-size",
				Description: fmt.Sprintf("Pods request %.1f%% of the CPU and %.1f%% of the memory",
					state.CPUUtilization, state.MemoryUtilization),
				RiskLevel:  "low",
				Confidence: 0.7,
			})
		}
	}

	return opportunities
}

// allSpotCost is what the pool's nodes cost per hour on Spot. A node without a
// Spot price counts as the whole current cost, so no saving is claimed.
func (a *Analyzer) allSpotCost(ctx context.Context, np kubernetes.NodePoolInfo) float64 {
	total := 0.0
	for _, n := range np.ActualNodes {
		cost := a.recommender.EstimateCost(ctx, []string{n.InstanceType}, "spot", 1)
		if cost <= 0 {
			return math.Inf(1)
		}
		total += cost
	}
	return total
}

// analyzePricingTrends analyzes pricing trends for instance types
func (a *Analyzer) analyzePricingTrends(ctx context.Context, instanceTypes []string) map[string]*PricingTrend {
	trends := make(map[string]*PricingTrend)

	for _, it := range instanceTypes {
		// Get current pricing
		onDemandPrice := a.recommender.EstimateCost(ctx, []string{it}, "on-demand", 1)
		spotPrice := a.recommender.EstimateCost(ctx, []string{it}, "spot", 1)

		var spotSavings float64
		if onDemandPrice > 0 {
			spotSavings = ((onDemandPrice - spotPrice) / onDemandPrice) * 100
		}

		trends[it] = &PricingTrend{
			InstanceType:  it,
			OnDemandPrice: onDemandPrice,
			SpotPrice:     spotPrice,
			SpotSavings:   spotSavings,
			Availability:  "unknown", // no source for it
			Trend:         "unknown", // no history is kept
		}
	}

	return trends
}

// assessRisks assesses risks associated with optimizing this NodePool
func (a *Analyzer) assessRisks(np kubernetes.NodePoolInfo, state *NodePoolState) []string {
	var risks []string

	// Check if NodePool has production-like labels
	if np.Labels != nil {
		if env, ok := np.Labels["environment"]; ok && (env == "production" || env == "prod") {
			risks = append(risks, "Production NodePool - requires careful optimization")
		}
	}

	// Check utilization - low utilization might indicate bursty workloads
	if state.CPUUtilization < 20 {
		risks = append(risks, "Very low CPU utilization - may indicate bursty workloads")
	}

	// Check if already using spot
	if state.CapacityType == "spot" {
		risks = append(risks, "Already using spot instances - limited further optimization")
	}

	// Check node count - very few nodes might indicate critical workloads
	if state.CurrentNodes < 3 {
		risks = append(risks, "Low node count - optimization may impact availability")
	}

	return risks
}

// calculateConfidence calculates confidence in optimization recommendations
func (a *Analyzer) calculateConfidence(state *NodePoolState, opportunities []OptimizationOpportunity, risks []string) float64 {
	confidence := 0.8 // Base confidence

	// Reduce confidence if there are many risks
	confidence -= float64(len(risks)) * 0.1

	// Increase confidence if utilization is moderate (not too low, not too high)
	if state.CPUUtilization > 30 && state.CPUUtilization < 80 {
		confidence += 0.1
	}

	// Increase confidence if we have multiple opportunities
	if len(opportunities) > 1 {
		confidence += 0.05
	}

	// Ensure confidence is between 0 and 1
	if confidence < 0.1 {
		confidence = 0.1
	}
	if confidence > 1.0 {
		confidence = 1.0
	}

	return confidence
}
