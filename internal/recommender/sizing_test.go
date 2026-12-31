package recommender

import (
	"context"
	"errors"
	"testing"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/spotmarket"
	"github.com/karpenter-optimizer/internal/usage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sizingRecommender knows three amd64 types; the fake answers one price for
// both capacity types.
func sizingRecommender() *Recommender {
	return &Recommender{
		config: &config.Config{AWSRegion: "eu-west-1"},
		prices: &fakePricingProvider{
			instanceTypes: []string{"c5.xlarge", "c6a.xlarge", "m5.xlarge", "m5.2xlarge"},
			specs: map[string]awspricing.InstanceSpec{
				"c5.xlarge": {VCPU: 4, MemoryGiB: 8}, "c6a.xlarge": {VCPU: 4, MemoryGiB: 8},
				"m5.xlarge": {VCPU: 4, MemoryGiB: 16}, "m5.2xlarge": {VCPU: 8, MemoryGiB: 32},
			},
			prices: map[string]float64{"c5.xlarge": 0.10, "c6a.xlarge": 0.09, "m5.xlarge": 0.12, "m5.2xlarge": 0.24},
		},
	}
}

func sizedNode(it, capacityType string, cpu, memory float64) kubernetes.NodeInfo {
	return kubernetes.NodeInfo{
		InstanceType: it, CapacityType: capacityType, Architecture: "amd64",
		CPUUsage:    &kubernetes.NodeUsage{Used: cpu, Allocatable: 7.9},
		MemoryUsage: &kubernetes.NodeUsage{Used: memory, Allocatable: 29},
	}
}

func recommend(t *testing.T, rec *Recommender, nodes ...kubernetes.NodeInfo) NodePoolCapacityRecommendation {
	t.Helper()
	got, err := rec.GenerateRecommendationsFromNodePools(context.Background(),
		[]kubernetes.NodePoolInfo{{Name: "general", CurrentNodes: len(nodes), ActualNodes: nodes}}, nil)
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0]
}

func TestSizingHoldsWhatThePodsNeed(t *testing.T) {
	// 4 big nodes, each a quarter full: 8 CPU and 20 GiB requested in all.
	n := sizedNode("m5.2xlarge", "on-demand", 2, 5)
	got := recommend(t, sizingRecommender(), n, n, n, n)

	require.True(t, got.HasRecommendation, got.Reasoning)
	assert.Len(t, got.RecommendedInstanceTypes, 1, "one type per setup: a number of nodes of several types cannot be read")
	assert.GreaterOrEqual(t, got.RecommendedTotalCPU, 8*sizingHeadroom)
	assert.GreaterOrEqual(t, got.RecommendedTotalMemory, 20*sizingHeadroom)
	assert.GreaterOrEqual(t, got.RecommendedNodes, minNodesKept)
	assert.Equal(t, "on-demand", got.CapacityType)
	assert.InDelta(t, 0.96, got.CurrentCost, 1e-9)
	assert.InDelta(t, got.CurrentCost-got.RecommendedCost, got.CostSavings, 1e-9)
}

func TestSizingCountsDaemonSetsAndTheLargestPod(t *testing.T) {
	d := poolDemand{cpu: 10, memory: 10}
	assert.Equal(t, 3, d.nodesFor(3.92, 6, 1))
	d.daemonCPU = 1
	assert.Equal(t, 4, d.nodesFor(3.92, 6, 1), "every node carries the DaemonSets")
	d.podCPU = 3
	assert.Equal(t, 0, d.nodesFor(3.92, 6, 1), "the largest pod does not fit beside the DaemonSets")
	assert.Equal(t, 3, poolDemand{}.nodesFor(4, 8, 3), "replicas stay apart")
	assert.Equal(t, 1, poolDemand{}.nodesFor(4, 8, 0))
}

func TestDemandUsesUsageOnlyWhenHigher(t *testing.T) {
	n := sizedNode("m5.2xlarge", "spot", 2, 5)
	n.PodNames = []string{"a/x", "a/y"}
	n.Pods = kubernetes.NodePodRequests{DaemonSetCPU: 0.5, DaemonSetMemory: 1, LargestCPU: 1, LargestMemory: 2}
	d := demandOf([]kubernetes.NodeInfo{n}, &usage.Snapshot{Window: "p95 over 24h", Pods: map[string]usage.PodUsage{
		"a/x": {CPUCores: 0.2, MemoryGiB: 6}, "a/y": {CPUCores: 0.1, MemoryGiB: 2},
	}})
	assert.InDelta(t, 1.5, d.cpu, 1e-9, "requests, less DaemonSets")
	assert.InDelta(t, 7, d.memory, 1e-9, "usage is above the requests")
	assert.InDelta(t, 0.3, d.usedCPU, 1e-9)
	assert.Equal(t, 1.0, d.podCPU)
	assert.Equal(t, "p95 over 24h", d.usageWindow)
}

func TestPoolsThatAreNotSized(t *testing.T) {
	gpu := sizedNode("g5.2xlarge", "on-demand", 1, 1)
	gpu.GPUCapacity = 1
	got := recommend(t, sizingRecommender(), gpu)
	assert.False(t, got.HasRecommendation)
	assert.Contains(t, got.Reasoning, "GPU nodes are not resized")

	unread := sizedNode("m5.2xlarge", "on-demand", 0, 0)
	unread.PodsUnknown = true
	got = recommend(t, sizingRecommender(), unread)
	assert.False(t, got.HasRecommendation, "a node whose pods could not be read is not empty")
	assert.Contains(t, got.Reasoning, "could not be read")

	n := sizedNode("m5.2xlarge", "on-demand", 1, 1)
	unpriced := sizedNode("mystery.large", "on-demand", 1, 1)
	got = recommend(t, sizingRecommender(), n, n, n, unpriced)
	assert.False(t, got.HasRecommendation)
	assert.Contains(t, got.Reasoning, "no known price")
}

// While the list of types is not there only a few are compared, so that no type
// is cheaper is not known.
func TestFewTypesComparedIsSaid(t *testing.T) {
	for err, want := range map[error]struct{ few, text string }{
		awspricing.ErrCatalogLoading: {TypesLoading, "still being downloaded"},
		errors.New("no network"):     {TypesUnavailable, "could not be read"},
	} {
		rec := sizingRecommender()
		rec.prices.(*fakePricingProvider).listErr = err
		got := recommend(t, rec, sizedNode("c6a.xlarge", "on-demand", 2, 5))
		assert.False(t, got.HasRecommendation)
		assert.Equal(t, want.few, got.FewTypes)
		assert.Contains(t, got.Reasoning, want.text)
		assert.NotContains(t, got.Reasoning, "No instance type the NodePool allows")
	}
	assert.Empty(t, recommend(t, sizingRecommender(), sizedNode("c6a.xlarge", "on-demand", 2, 5)).FewTypes)
}

func TestANearlyEmptyPoolIsSaid(t *testing.T) {
	// The cheapest type already, with almost nothing on it.
	got := recommend(t, sizingRecommender(), sizedNode("c6a.xlarge", "on-demand", 0.2, 0.5))
	assert.False(t, got.HasRecommendation)
	assert.True(t, got.NearlyEmpty)
	assert.Contains(t, got.Reasoning, "Current setup: 1 node providing")
	assert.Contains(t, got.Reasoning, "It is nearly empty: what could be saved is the node itself")

	got = recommend(t, sizingRecommender(), sizedNode("c6a.xlarge", "on-demand", 0.2, 20))
	assert.False(t, got.NearlyEmpty, "its memory is in use")
	assert.NotContains(t, got.Reasoning, "nearly empty")

	gpu := sizedNode("g5.2xlarge", "on-demand", 0.2, 0.5)
	gpu.GPUCapacity = 1
	assert.False(t, recommend(t, sizingRecommender(), gpu).NearlyEmpty, "its GPU may be busy")
}

func TestSpotRankingWeighsInterruptions(t *testing.T) {
	rec := sizingRecommender()
	rec.SetSpotMarket(fakeSpotMarket{
		"c5.xlarge":  {PricePerHour: 0.075, Band: 0},
		"c6a.xlarge": {PricePerHour: 0.070, Band: 3},
		"m5.xlarge":  {PricePerHour: 0.080, Band: 1},
		"m5.2xlarge": {PricePerHour: 0.200, Band: 0},
	})
	d := poolDemand{cpu: 9, memory: 9}
	best, ok := rec.cheapestSetup(context.Background(), d, "amd64", 1, 3, true)
	require.True(t, ok)
	assert.Equal(t, "c5.xlarge", best.instanceType, "7% dearer, but calm")
	assert.InDelta(t, 0.225, best.cost, 1e-9, "the cost shown has no penalty in it")
	assert.Equal(t, []string{"c6a.xlarge", "m5.xlarge"}, best.alternatives)
	assert.Equal(t, PricingSourceSpotMarket, best.source)

	// On-demand is never interrupted.
	best, _ = rec.cheapestSetup(context.Background(), d, "amd64", 0, 3, true)
	assert.Equal(t, "c6a.xlarge", best.instanceType)
	assert.Equal(t, "15-20%", rec.interruptionLabel("c6a.xlarge"))
	assert.Empty(t, rec.interruptionLabel("nope.large"))
}

func TestAGuessedSpotPriceNeverBeatsARealOne(t *testing.T) {
	rec := sizingRecommender()
	// c6a.xlarge has no market price; its guess (0.09 here) looks cheaper.
	rec.SetSpotMarket(fakeSpotMarket{
		"c5.xlarge": {PricePerHour: 0.10}, "m5.xlarge": {PricePerHour: 0.12}, "m5.2xlarge": {PricePerHour: 0.20},
	})
	n := sizedNode("m5.2xlarge", "spot", 2, 3)
	got := recommend(t, rec, n, n, n, n)
	require.True(t, got.HasRecommendation, got.Reasoning)
	assert.Equal(t, []string{"c5.xlarge"}, got.RecommendedInstanceTypes)
	assert.NotContains(t, got.AlternativeInstanceTypes, "c6a.xlarge")
	assert.Equal(t, PricingSourceSpotMarket, got.PricingSource)
}

func TestCapacityTypeIsKept(t *testing.T) {
	rec := sizingRecommender()
	rec.SetSpotMarket(fakeSpotMarket{
		"c5.xlarge": {PricePerHour: 0.03}, "c6a.xlarge": {PricePerHour: 0.03},
		"m5.xlarge": {PricePerHour: 0.04}, "m5.2xlarge": {PricePerHour: 0.08},
	})
	od, spot := sizedNode("m5.2xlarge", "on-demand", 2, 3), sizedNode("m5.2xlarge", "spot", 2, 3)
	got := recommend(t, rec, od, od, spot, spot)
	assert.Equal(t, "mixed", got.CapacityType)
	require.True(t, got.HasRecommendation, got.Reasoning)
	// 3 nodes, half at the Spot price and half at the on-demand price.
	assert.InDelta(t, 3*(0.09+0.03)/2, got.RecommendedCost, 1e-9)

	all, err := rec.GenerateSpotRecommendationsFromNodePools(context.Background(),
		[]kubernetes.NodePoolInfo{{Name: "general", CurrentNodes: 3, ActualNodes: []kubernetes.NodeInfo{od, od, od}}})
	require.NoError(t, err)
	assert.Equal(t, "spot", all[0].CapacityType)
	assert.Contains(t, all[0].Reasoning, "moves 3 on-demand nodes to Spot")
}

func TestAllocatableLeavesRoomForTheKubelet(t *testing.T) {
	cpu, memory := allocatable(4, 8)
	assert.InDelta(t, 3.92, cpu, 1e-9)
	assert.InDelta(t, 6.4, memory, 0.1)
	_, memory = allocatable(16, 32)
	assert.InDelta(t, 26.7, memory, 0.1)
	cpu, memory = allocatable(0, 0)
	assert.Zero(t, memory)
	assert.Zero(t, cpu)
}

var _ spotOffers = (*spotmarket.Market)(nil)

func TestNodesBeingRemovedLeaveTheirPodsBehind(t *testing.T) {
	n := sizedNode("m5.2xlarge", "on-demand", 2, 5)
	old := sizedNode("m5.2xlarge", "on-demand", 7, 25)
	old.LeavingSince = "2026-01-01T00:00:00Z"

	got := recommend(t, sizingRecommender(), n, n, n, n, old)
	assert.Equal(t, 4, got.CurrentNodes)
	assert.InDelta(t, 0.96, got.CurrentCost, 1e-9, "removing the old node is not a saving of the new setup")
	assert.Contains(t, got.Reasoning, "Nodes being removed: 1")
	require.True(t, got.HasRecommendation, got.Reasoning)
	assert.GreaterOrEqual(t, got.RecommendedTotalCPU, 15*sizingHeadroom, "its pods need a place too")

	got = recommend(t, sizingRecommender(), old)
	assert.False(t, got.HasRecommendation)
	assert.Equal(t, "All nodes of this NodePool are being removed.", got.Reasoning)
}

func TestPodsPerNode(t *testing.T) {
	for it, want := range map[string]int{"m7g.medium": 8, "t3.medium": 17, "t4g.small": 11, "m6g.large": 29, "t3.large": 35, "c6gn.xlarge": 58, "r7g.2xlarge": 58, "m5.4xlarge": 234, "t3.micro": 4} {
		assert.Equal(t, want, podsOnType(it), it)
	}
	d := poolDemand{pods: 100, daemonPods: 8}
	assert.Equal(t, 3, d.nodesForPods("m5.xlarge"), "110 pods with headroom, 50 on each")
	assert.Equal(t, 63, d.podsEach(2))
	d.podLimit = 110
	assert.Equal(t, 2, d.nodesForPods("m5.xlarge"), "the setting of the pool wins")
	d.podLimit = 8
	assert.Equal(t, 0, d.nodesForPods("m5.xlarge"), "the DaemonSets fill a node")
}

// Many small pods need more nodes than their CPU and memory do.
func TestSizingCountsThePodsANodeTakes(t *testing.T) {
	n := sizedNode("m5.2xlarge", "on-demand", 1, 5)
	n.MaxPods = 58
	n.Pods = kubernetes.NodePodRequests{Others: 45, DaemonSets: 8}
	got := recommend(t, sizingRecommender(), n, n, n, n, n)
	require.True(t, got.HasRecommendation, got.Reasoning)
	assert.Equal(t, 5, got.RecommendedNodes, "225 pods and 10%, 50 on each node")
	require.NotNil(t, got.MorePods)
	assert.Less(t, got.MorePods.Nodes, 5)
	assert.Less(t, got.MorePods.Cost, got.RecommendedCost)
	assert.Greater(t, got.MorePods.Pods, got.MorePods.MaxPods)

	n.MaxPods = 110 // a setting, the same for every type
	more := recommend(t, sizingRecommender(), n, n, n, n, n)
	assert.Less(t, more.RecommendedNodes, 5)
	assert.Nil(t, more.MorePods)
}
