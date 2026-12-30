package recommender

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/spotmarket"
	"github.com/stretchr/testify/assert"
)

type fakePricingProvider struct {
	instanceTypes   []string
	listErr         error
	prices          map[string]float64
	priceErrors     map[string]error
	defaultPriceErr error
	specs           map[string]awspricing.InstanceSpec
}

func (f *fakePricingProvider) InstanceSpec(instanceType string) (awspricing.InstanceSpec, bool) {
	spec, ok := f.specs[instanceType]
	return spec, ok
}

func (f *fakePricingProvider) GetAvailableEC2InstanceTypes(context.Context, string) ([]string, error) {
	return f.instanceTypes, f.listErr
}

func (f *fakePricingProvider) GetProductPrice(_ context.Context, instanceType, _ string) (float64, error) {
	if err, ok := f.priceErrors[instanceType]; ok {
		return 0, err
	}
	if price, ok := f.prices[instanceType]; ok {
		return price, nil
	}
	if f.defaultPriceErr != nil {
		return 0, f.defaultPriceErr
	}
	return 0, errors.Join(awspricing.ErrNoPricingFound, errors.New("instance unavailable in region"))
}

func TestNewRecommender(t *testing.T) {
	cfg := &config.Config{}
	rec := NewRecommender(cfg)

	assert.NotNil(t, rec)
}

func TestEstimateCost(t *testing.T) {
	cfg := &config.Config{}
	rec := NewRecommender(cfg)
	ctx := context.Background()

	tests := []struct {
		name          string
		instanceTypes []string
		capacityType  string
		nodeCount     int
		expectError   bool
	}{
		{
			name:          "valid on-demand instance",
			instanceTypes: []string{"m5.large"},
			capacityType:  "on-demand",
			nodeCount:     1,
			expectError:   false,
		},
		{
			name:          "valid spot instance",
			instanceTypes: []string{"m5.large"},
			capacityType:  "spot",
			nodeCount:     1,
			expectError:   false,
		},
		{
			name:          "multiple nodes",
			instanceTypes: []string{"m5.large"},
			capacityType:  "on-demand",
			nodeCount:     3,
			expectError:   false,
		},
		{
			name:          "invalid instance type",
			instanceTypes: []string{"invalid.type"},
			capacityType:  "on-demand",
			nodeCount:     1,
			expectError:   false, // Should fallback gracefully
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cost := rec.EstimateCost(ctx, tt.instanceTypes, tt.capacityType, tt.nodeCount)

			if !tt.expectError {
				assert.GreaterOrEqual(t, cost, 0.0, "Cost should be non-negative")
			}
		})
	}
}

func TestEstimateInstanceCapacity(t *testing.T) {
	cfg := &config.Config{}
	rec := NewRecommender(cfg)

	tests := []struct {
		name         string
		instanceType string
		expectCPU    float64
		expectMemory float64
	}{
		{
			name:         "m5.large",
			instanceType: "m5.large",
			expectCPU:    2.0,
			expectMemory: 8.0,
		},
		{
			name:         "m5.xlarge",
			instanceType: "m5.xlarge",
			expectCPU:    4.0,
			expectMemory: 16.0,
		},
		{
			name:         "unknown instance type",
			instanceType: "unknown.type",
			expectCPU:    4.0, // Default fallback
			expectMemory: 8.0, // Default fallback
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cpu, memory := rec.estimateInstanceCapacity(tt.instanceType)

			assert.Equal(t, tt.expectCPU, cpu, "CPU should match expected value")
			assert.Equal(t, tt.expectMemory, memory, "Memory should match expected value")
		})
	}
}

func TestChinaHardcodedCandidatesExcludeUnavailableFamilies(t *testing.T) {
	rec := &Recommender{
		config: &config.Config{AWSRegion: "cn-north-1"},
		prices: &fakePricingProvider{
			listErr:         errors.New("pricing index unavailable"),
			defaultPriceErr: errors.New("pricing API unavailable"),
		},
	}

	got, _ := rec.getCandidateInstanceTypes("amd64", 4, 16)
	assert.NotEmpty(t, got, "China should still use the non-AMD hardcoded fallback")
	for _, instanceType := range got {
		family, _, _ := strings.Cut(instanceType, ".")
		assert.NotContains(t, []string{"m6a", "c6a", "r6a", "x2gd", "x8g"}, strings.ToLower(family), "%s has no China regional offering", instanceType)
	}
}

func TestChinaHardcodedCandidateHelperExcludesUnavailableFamilies(t *testing.T) {
	rec := &Recommender{config: &config.Config{AWSRegion: "cn-north-1"}}
	got := rec.getHardcodedCandidateInstanceTypes("amd64", 4, 16)
	assert.NotEmpty(t, got)
	for _, instanceType := range got {
		family, _, _ := strings.Cut(instanceType, ".")
		assert.NotContains(t, []string{"m6a", "c6a", "r6a", "x2gd", "x8g"}, strings.ToLower(family), "%s has no China regional offering", instanceType)
	}
}

func TestFilterUnavailableChinaInstanceTypes(t *testing.T) {
	input := []string{"m6a.xlarge", "c6a.2xlarge", "r6a.large", "c5a.xlarge", "m5a.xlarge", "r5a.xlarge", "t3a.xlarge", "x2gd.xlarge", "x8g.xlarge", "m6i.xlarge", "m7g.large", "c6gn.xlarge"}
	got := filterUnavailableChinaInstanceTypes(input)
	assert.Equal(t, []string{"c5a.xlarge", "m5a.xlarge", "r5a.xlarge", "t3a.xlarge", "m6i.xlarge", "m7g.large", "c6gn.xlarge"}, got)
}

func TestChinaDiscoveredCandidatesExcludeUnavailableFamilies(t *testing.T) {
	rec := &Recommender{
		config: &config.Config{AWSRegion: "cn-north-1"},
		prices: &fakePricingProvider{
			instanceTypes: []string{"m6a.xlarge", "m6i.xlarge", "x2gd.xlarge", "c6gn.xlarge"},
			prices:        map[string]float64{"m6a.xlarge": 1, "m6i.xlarge": 2, "x2gd.xlarge": 1, "c6gn.xlarge": 1},
		},
	}

	got, _ := rec.getCandidateInstanceTypes("amd64", 4, 16)
	assert.NotContains(t, got, "m6a.xlarge")
	assert.NotContains(t, got, "x2gd.xlarge")
	assert.Contains(t, got, "m6i.xlarge")
	assert.Contains(t, got, "c6gn.xlarge")
}

func TestChinaFallbackPriceIsRegionSpecific(t *testing.T) {
	for _, tt := range []struct {
		region string
		want   float64
	}{
		{region: "cn-north-1", want: 2.02642},
		{region: "cn-northwest-1", want: 1.35551},
	} {
		t.Run(tt.region, func(t *testing.T) {
			rec := &Recommender{config: &config.Config{AWSRegion: tt.region}}
			result, sources := rec.EstimateCostWithSource(context.Background(), []string{"m6i.xlarge"}, "on-demand", 1)
			assert.Equal(t, tt.want, result.Cost)
			assert.Equal(t, "CNY", result.Currency)
			assert.Equal(t, PricingSourceRegionalFallback, result.Source)
			assert.Equal(t, PricingSourceRegionalFallback, sources["m6i.xlarge"])
		})
	}
}

func TestChinaAMDFallbackPricesAreRegionSpecific(t *testing.T) {
	for _, tt := range []struct {
		region       string
		instanceType string
		want         float64
	}{
		{region: "cn-north-1", instanceType: "c5a.xlarge", want: 1.328},
		{region: "cn-north-1", instanceType: "m5a.xlarge", want: 1.821},
		{region: "cn-north-1", instanceType: "r5a.xlarge", want: 2.193},
		{region: "cn-north-1", instanceType: "t3a.xlarge", want: 0.9464},
		{region: "cn-northwest-1", instanceType: "c5a.xlarge", want: 0.89},
		{region: "cn-northwest-1", instanceType: "m5a.xlarge", want: 1.219},
		{region: "cn-northwest-1", instanceType: "r5a.xlarge", want: 1.59},
		{region: "cn-northwest-1", instanceType: "t3a.xlarge", want: 0.6901},
	} {
		t.Run(tt.region+"/"+tt.instanceType, func(t *testing.T) {
			rec := &Recommender{config: &config.Config{AWSRegion: tt.region}}
			result, _ := rec.EstimateCostWithSource(context.Background(), []string{tt.instanceType}, "on-demand", 1)
			assert.Equal(t, tt.want, result.Cost)
			assert.Equal(t, "CNY", result.Currency)
		})
	}
}

func TestChinaFallbackPriceDoesNotMaskRegionalNoProduct(t *testing.T) {
	rec := &Recommender{
		config: &config.Config{AWSRegion: "cn-north-1"},
		prices: &fakePricingProvider{
			priceErrors: map[string]error{"m6i.xlarge": awspricing.ErrNoPricingFound},
		},
	}
	result, _ := rec.EstimateCostWithSource(context.Background(), []string{"m6i.xlarge"}, "on-demand", 1)
	assert.Zero(t, result.Cost)
	assert.Equal(t, PricingSourceUnknown, result.Source)
}

func TestChinaFallbackSpotPriceUsesEstimateDiscount(t *testing.T) {
	rec := &Recommender{config: &config.Config{AWSRegion: "cn-north-1"}}
	result, _ := rec.EstimateCostWithSource(context.Background(), []string{"m6i.xlarge"}, "spot", 1)
	assert.InDelta(t, 2.02642*awspricing.SpotDiscountFactor, result.Cost, 0.000001)
	assert.Equal(t, PricingSourceRegionalFallback, result.Source)
}

func TestUSEast1FallbackPricesMatchPricingSnapshot(t *testing.T) {
	rec := &Recommender{config: &config.Config{AWSRegion: "us-east-1"}}
	result, sources := rec.EstimateCostWithSource(context.Background(), []string{"x8g.xlarge", "r8i.xlarge"}, "on-demand", 2)
	assert.InDelta(t, 0.3908+0.27784, result.Cost, 0.000001)
	assert.Equal(t, PricingSourceHardcoded, result.Source)
	assert.Equal(t, PricingSourceHardcoded, sources["x8g.xlarge"])
}

func TestUSEast1FallbackDoesNotOverrideRegionalNoProduct(t *testing.T) {
	rec := &Recommender{
		config: &config.Config{AWSRegion: "us-east-1"},
		prices: &fakePricingProvider{
			priceErrors: map[string]error{"m5.large": awspricing.ErrNoPricingFound},
		},
	}
	result, _ := rec.EstimateCostWithSource(context.Background(), []string{"m5.large"}, "on-demand", 1)
	assert.Zero(t, result.Cost)
	assert.Equal(t, PricingSourceUnknown, result.Source)
}

func TestUSFallbackPricesAreNotUsedOutsideUSEast1(t *testing.T) {
	rec := &Recommender{config: &config.Config{AWSRegion: "eu-west-1"}}
	result, _ := rec.EstimateCostWithSource(context.Background(), []string{"m6i.xlarge"}, "on-demand", 1)
	assert.Zero(t, result.Cost, "without regional pricing, us-east-1 fallback must not be reused")
	assert.Equal(t, PricingSourceUnknown, result.Source)
}

func TestChinaOptimizationSkipsUnpricedCandidate(t *testing.T) {
	rec := &Recommender{
		config: &config.Config{AWSRegion: "cn-north-1"},
		prices: &fakePricingProvider{
			instanceTypes: []string{"m6a.xlarge", "m6i.xlarge"},
			prices:        map[string]float64{"m6i.xlarge": 0.2},
		},
	}

	best, ok := rec.cheapestSetup(context.Background(), poolDemand{cpu: 2, memory: 4}, "amd64", 0, 1, false)
	assert.True(t, ok)
	assert.Equal(t, "m6i.xlarge", best.instanceType)
	assert.Equal(t, 1, best.nodes)
	assert.Equal(t, 0.2, best.cost)
	assert.Empty(t, best.alternatives)
}

func TestDiscoveredCandidatesAreInterchangeableSizes(t *testing.T) {
	specs := map[string]awspricing.InstanceSpec{
		"c7g.medium":   {VCPU: 1, MemoryGiB: 2},
		"c7g.xlarge":   {VCPU: 4, MemoryGiB: 8},
		"c7g.4xlarge":  {VCPU: 16, MemoryGiB: 32},
		"c7g.12xlarge": {VCPU: 48, MemoryGiB: 96},
		"t4g.xlarge":   {VCPU: 4, MemoryGiB: 8},
		"i4g.xlarge":   {VCPU: 4, MemoryGiB: 8},
		"im4gn.xlarge": {VCPU: 4, MemoryGiB: 8},
	}
	fake := &fakePricingProvider{specs: specs, prices: map[string]float64{}}
	for it, spec := range specs {
		fake.instanceTypes = append(fake.instanceTypes, it)
		fake.prices[it] = spec.VCPU * 0.04
	}
	rec := &Recommender{config: &config.Config{AWSRegion: "eu-west-1"}, prices: fake}

	got, few := rec.getCandidateInstanceTypes("arm64", 28, 56)
	assert.ElementsMatch(t, []string{"c7g.xlarge", "c7g.4xlarge"}, got)
	assert.Empty(t, few)
	got, _ = rec.getCandidateInstanceTypes("arm64", 400, 800)
	assert.Contains(t, got, "c7g.12xlarge", "a large pool may use larger nodes")
}

func TestInstanceCapacityPrefersTheRealSize(t *testing.T) {
	rec := &Recommender{config: &config.Config{}, prices: &fakePricingProvider{
		specs: map[string]awspricing.InstanceSpec{"m6a.12xlarge": {VCPU: 48, MemoryGiB: 192}},
	}}
	cpu, mem := rec.estimateInstanceCapacity("m6a.12xlarge")
	assert.Equal(t, 48.0, cpu)
	assert.Equal(t, 192.0, mem)
}

type fakeSpotMarket map[string]spotmarket.Offer

func (f fakeSpotMarket) Lookup(it string) (spotmarket.Offer, bool) {
	o, ok := f[it]
	return o, ok
}

func TestSpotPriceSources(t *testing.T) {
	// The pricing client answers spot with its discount already applied.
	rec := &Recommender{
		config: &config.Config{AWSRegion: "eu-west-1"},
		prices: &fakePricingProvider{prices: map[string]float64{"c5.xlarge": 0.05, "m5.large": 0.03}},
	}
	rec.SetSpotMarket(fakeSpotMarket{"c5.xlarge": {PricePerHour: 0.075}, "m5.large": {Band: 1}})

	// A market price is used as it is, not discounted again.
	res, _ := rec.EstimateCostWithSource(context.Background(), []string{"c5.xlarge"}, "spot", 2)
	assert.InDelta(t, 0.15, res.Cost, 1e-9)
	assert.Equal(t, PricingSourceSpotMarket, res.Source)

	// On-demand never takes the Spot price.
	res, _ = rec.EstimateCostWithSource(context.Background(), []string{"c5.xlarge"}, "on-demand", 1)
	assert.Equal(t, PricingSourceAWSPricingAPI, res.Source)

	// Without a market price the discount is a guess, and says so.
	res, _ = rec.EstimateCostWithSource(context.Background(), []string{"m5.large"}, "spot", 1)
	assert.InDelta(t, 0.03, res.Cost, 1e-9)
	assert.Equal(t, PricingSourceSpotEstimate, res.Source)

	// One guess in a total makes the total a guess.
	res, _ = rec.EstimateCostWithSource(context.Background(), []string{"c5.xlarge", "m5.large"}, "spot", 2)
	assert.Equal(t, PricingSourceSpotEstimate, res.Source)
}

func TestSpotMarketBeatsTheUSEast1Snapshot(t *testing.T) {
	rec := &Recommender{config: &config.Config{AWSRegion: "us-east-1"}}
	rec.SetSpotMarket(fakeSpotMarket{"m6i.large": {PricePerHour: 0.04}})
	res, _ := rec.EstimateCostWithSource(context.Background(), []string{"m6i.large"}, "spot", 1)
	assert.InDelta(t, 0.04, res.Cost, 1e-9)
	res, _ = rec.EstimateCostWithSource(context.Background(), []string{"m6i.large"}, "on-demand", 1)
	assert.InDelta(t, 0.096, res.Cost, 1e-9)
}

func TestCombinePricingSources(t *testing.T) {
	assert.Equal(t, PricingSourceAWSPricingAPI, CombinePricingSources(PricingSourceUnknown, PricingSourceAWSPricingAPI))
	assert.Equal(t, PricingSourceSpotMarket, CombinePricingSources(PricingSourceSpotMarket, PricingSourceAWSPricingAPI))
	assert.Equal(t, PricingSourceSpotEstimate, CombinePricingSources(PricingSourceAWSPricingAPI, PricingSourceSpotEstimate))
	assert.Equal(t, PricingSourceHardcoded, CombinePricingSources(PricingSourceHardcoded, PricingSourceUnknown))
}
