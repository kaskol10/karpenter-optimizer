package api

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestCapacityWhatIf(t *testing.T) {
	t.Parallel()
	prices := map[string]float64{
		"c5.xlarge/spot": 0.075, "c5.xlarge/on-demand": 0.19,
		"m5.large/spot": 0.03, "m5.large/on-demand": 0.1,
		"odd.large/on-demand": 1,
	}
	price := func(it, ct string) (float64, string, bool) {
		p, ok := prices[it+"/"+ct]
		source := "aws-pricing-api"
		if ct == "spot" {
			source = "spot-market"
		}
		if it == "m5.large" && ct == "spot" {
			source = "spot-estimate"
		}
		return p, source, ok
	}
	node := func(it, ct string) kubernetes.NodeInfo {
		return kubernetes.NodeInfo{InstanceType: it, CapacityType: ct}
	}
	is := func(c CapacityCost, want float64, source string) {
		t.Helper()
		if c.PerHour == nil || math.Abs(*c.PerHour-want) > 1e-9 || c.Source != source {
			t.Errorf("got %v (%s), want %v (%s)", c.PerHour, c.Source, want, source)
		}
	}

	w := capacityWhatIf([]kubernetes.NodeInfo{node("m5.large", ""), node("c5.xlarge", "spot"), node("c5.xlarge", "on-demand")}, price, nil)
	if w.SpotNodes != 1 || w.OnDemandNodes != 2 {
		t.Errorf("nodes = %d spot, %d on-demand", w.SpotNodes, w.OnDemandNodes)
	}
	is(w.Current, 0.075+0.19+0.1, "spot-market")
	is(w.AllSpot, 2*0.075+0.03, "spot-estimate")
	is(w.AllOnDemand, 2*0.19+0.1, "aws-pricing-api")
	if len(w.ByType) != 2 || w.ByType[0].InstanceType != "c5.xlarge" || w.ByType[0].SpotNodes != 1 || w.ByType[0].Interruption != nil {
		t.Errorf("by type = %+v", w.ByType)
	}

	// A type with no Spot price: no Spot total, instead of a sum that skips it.
	w = capacityWhatIf([]kubernetes.NodeInfo{node("c5.xlarge", "on-demand"), node("odd.large", "on-demand"), node("m5.large", "on-demand")}, price, nil)
	if w.AllSpot.PerHour != nil || w.AllSpot.Source != "" {
		t.Errorf("all spot = %+v, want unknown", w.AllSpot)
	}
	is(w.Current, 0.19+1+0.1, "aws-pricing-api")

	if capacityWhatIf(nil, price, nil) != nil || capacityWhatIf([]kubernetes.NodeInfo{{}}, price, nil) != nil || capacityWhatIf([]kubernetes.NodeInfo{node("c5.xlarge", "spot")}, nil, nil) != nil {
		t.Error("nothing to price: want nil")
	}
}

func TestNodePoolJSONKeepsItsFields(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(withWhatIf([]kubernetes.NodePoolInfo{{Name: "general"}}, nil, nil))
	if err != nil || !strings.Contains(string(b), `"name":"general"`) || strings.Contains(string(b), "capacityWhatIf") {
		t.Errorf("%s, %v", b, err)
	}
}
