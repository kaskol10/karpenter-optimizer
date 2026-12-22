package recommender

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestNodePoolPatchOnlyChangesTheNamedTypes(t *testing.T) {
	req := func(key, op string, values ...interface{}) interface{} {
		return map[string]interface{}{"key": key, "operator": op, "values": values}
	}
	np := kubernetes.NodePoolInfo{
		RequirementsPath: "spec.template.spec.requirements",
		RawRequirements: []interface{}{
			req("karpenter.sh/capacity-type", "In", "spot"),
			req("karpenter.k8s.aws/instance-cpu", "Gt", "3"),
			req("node.kubernetes.io/instance-type", "In", "m5.xlarge"),
			req("topology.kubernetes.io/zone", "NotIn", "eu-west-1a"),
		},
	}
	got := nodePoolPatch(np, []string{"m6g.xlarge", "m7g.xlarge"})
	require.NotNil(t, got)
	assert.Contains(t, got.Before, "m5.xlarge")
	assert.Equal(t, `requirements:
- key: karpenter.sh/capacity-type
  operator: In
  values:
  - spot
- key: karpenter.k8s.aws/instance-cpu
  operator: Gt
  values:
  - "3"
- key: topology.kubernetes.io/zone
  operator: NotIn
  values:
  - eu-west-1a
- key: node.kubernetes.io/instance-type
  operator: In
  values:
  - m6g.xlarge
  - m7g.xlarge
`, got.After)

	assert.Nil(t, nodePoolPatch(kubernetes.NodePoolInfo{}, []string{"m6g.xlarge"}), "no patch when the block was not found")
}

func TestRiskOf(t *testing.T) {
	base := NodePoolCapacityRecommendation{CurrentNodes: 7, RecommendedNodes: 5, CapacityType: "spot", Interruption: "<5%", AlternativeInstanceTypes: []string{"a", "b", "c", "d"}, PricingSource: PricingSourceSpotMarket}
	for _, tc := range []struct {
		name    string
		change  func(*NodePoolCapacityRecommendation)
		band    int
		level   string
		reasons int
	}{
		{"calm Spot type at market price", func(*NodePoolCapacityRecommendation) {}, 0, RiskLow, 0},
		{"often taken back", func(r *NodePoolCapacityRecommendation) { r.Interruption = ">20%" }, 4, RiskHigh, 1},
		{"unknown rate", func(*NodePoolCapacityRecommendation) {}, -1, RiskMedium, 1},
		{"on-demand has no rate", func(r *NodePoolCapacityRecommendation) { r.CapacityType = "on-demand" }, -1, RiskLow, 0},
		{"few types", func(r *NodePoolCapacityRecommendation) { r.AlternativeInstanceTypes = nil }, 0, RiskMedium, 1},
		{"few nodes", func(r *NodePoolCapacityRecommendation) { r.RecommendedNodes = 2 }, 0, RiskMedium, 1},
		{"high stays high", func(r *NodePoolCapacityRecommendation) { r.PricingSource = PricingSourceHardcoded }, 4, RiskHigh, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := base
			tc.change(&rec)
			level, reasons := riskOf(rec, tc.band)
			assert.Equal(t, tc.level, level)
			assert.Len(t, reasons, tc.reasons, "%v", reasons)
		})
	}
}

func TestInstanceRules(t *testing.T) {
	req := func(key, op string, values ...interface{}) interface{} {
		return map[string]interface{}{"key": key, "operator": op, "values": values}
	}
	const p = "karpenter.k8s.aws/instance-"
	for _, tc := range []struct {
		rule      interface{}
		typ       string
		cpu, mem  float64
		wantAllow bool
	}{
		{req(p+"category", "In", "c", "m"), "c6gn.xlarge", 4, 8, true},
		{req(p+"category", "In", "c", "m"), "r6g.xlarge", 4, 32, false},
		{req(p+"family", "NotIn", "c6gn"), "c6gn.xlarge", 4, 8, false},
		{req(p+"generation", "Gt", "4"), "c4.xlarge", 4, 7.5, false},
		{req(p+"generation", "Gt", "4"), "c5.xlarge", 4, 8, true},
		{req(p+"memory", "Gt", "15095"), "c5.xlarge", 4, 8, false},
		{req(p+"memory", "Lt", "35095"), "m5.xlarge", 4, 16, true},
		{req(p+"cpu", "In", "4", "8"), "m5.4xlarge", 16, 64, false},
		{req(p+"size", "In", "xlarge"), "m5.2xlarge", 8, 32, false},
		{req(p+"cpu-manufacturer", "In", "intel"), "c5a.xlarge", 4, 8, false},
		{req(p+"cpu-manufacturer", "In", "aws"), "c7g.xlarge", 4, 8, true},
		{req(p+"hypervisor", "In", "nitro"), "m4.xlarge", 4, 16, false},
		{req("node.kubernetes.io/instance-type", "In", "m5.xlarge"), "m5.xlarge", 4, 16, true},
	} {
		rules, unchecked := instanceRulesOf([]interface{}{tc.rule, req("topology.kubernetes.io/zone", "In", "a")})
		require.Empty(t, unchecked)
		require.Len(t, rules, 1, "other requirements are not about the type")
		assert.Equal(t, tc.wantAllow, rules.allow(tc.typ, tc.cpu, tc.mem), "%v on %s", tc.rule, tc.typ)
	}

	_, unchecked := instanceRulesOf([]interface{}{req(p+"local-nvme", "Gt", "100")})
	assert.Equal(t, p+"local-nvme", unchecked)
	_, unchecked = instanceRulesOf([]interface{}{req(p+"cpu", "Exists")})
	assert.Equal(t, p+"cpu", unchecked, "an operator that is not understood must not be ignored")
}

func TestSizingKeepsToTheNodePoolsLimits(t *testing.T) {
	n := sizedNode("m5.2xlarge", "on-demand", 2, 5)
	pool := func(key, op string, values ...interface{}) kubernetes.NodePoolInfo {
		return kubernetes.NodePoolInfo{
			Name: "general", CurrentNodes: 4, ActualNodes: []kubernetes.NodeInfo{n, n, n, n}, RequirementsPath: "spec.template.spec.requirements",
			RawRequirements: []interface{}{map[string]interface{}{"key": key, "operator": op, "values": values}},
		}
	}
	got, err := sizingRecommender().SizeNodePools(t.Context(), []kubernetes.NodePoolInfo{
		pool("karpenter.k8s.aws/instance-memory", "Gt", "15000"),
		pool("karpenter.k8s.aws/instance-local-nvme", "Gt", "100"),
	})
	require.NoError(t, err)
	require.True(t, got[0].HasRecommendation, got[0].Reasoning)
	assert.Equal(t, []string{"m5.xlarge"}, got[0].RecommendedInstanceTypes, "the cheaper 8 GiB types are not allowed")
	assert.Contains(t, got[0].Patch.After, "instance-memory", "the owner's limit stays")
	assert.False(t, got[1].HasRecommendation)
	assert.Contains(t, got[1].Reasoning, "local-nvme")
}
