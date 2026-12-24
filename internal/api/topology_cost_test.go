package api

import (
	"testing"
	"time"
)

func TestAttachTopologyCost(t *testing.T) {
	t.Parallel()

	// #given: two nodes of one type (looked up once), an unknown capacity
	// type (priced as on-demand), an unpriceable type and no instance type
	nodes := []TopologyNode{
		{Name: "a", InstanceType: "g6e.12xlarge", CapacityType: "spot"},
		{Name: "b", InstanceType: "g6e.12xlarge", CapacityType: "spot"},
		{Name: "c", InstanceType: "m7i.large"},
		{Name: "d", InstanceType: "mystery.metal", CapacityType: "on-demand"},
		{Name: "e"},
	}
	calls := 0
	price := func(instanceType, capacityType string) (float64, string, bool) {
		calls++
		switch instanceType + "/" + capacityType {
		case "g6e.12xlarge/spot":
			return 2.5, "aws-pricing-api", true
		case "m7i.large/on-demand":
			return 0.1, "hardcoded", true
		}
		return 0, "", false
	}

	// #when
	attachTopologyCost(nodes, price)

	// #then
	if n := nodes[0]; n.CostPerHour == nil || *n.CostPerHour != 2.5 || n.CostSource != "aws-pricing-api" || n.PricedAs != "spot" {
		t.Errorf("a = %v %q %q, want 2.5 aws-pricing-api spot", n.CostPerHour, n.CostSource, n.PricedAs)
	}
	if n := nodes[2]; n.CostPerHour == nil || *n.CostPerHour != 0.1 || n.PricedAs != "on-demand" {
		t.Errorf("c = %v %q, want 0.1 priced as on-demand", n.CostPerHour, n.PricedAs)
	}
	if nodes[3].CostPerHour != nil || nodes[4].CostPerHour != nil {
		t.Errorf("unpriceable nodes must keep a nil cost, got %v / %v", nodes[3].CostPerHour, nodes[4].CostPerHour)
	}
	if calls != 3 {
		t.Errorf("price lookups = %d, want 3 (one per instance and capacity type)", calls)
	}
}

func TestAttachOtherCapacity(t *testing.T) {
	t.Parallel()

	prices := map[string]float64{
		"m7i.large/spot": 0.04, "m7i.large/on-demand": 0.1,
		"c7i.large/on-demand": 0.09, // no Spot price
	}
	price := func(instanceType, capacityType string) (float64, string, bool) {
		cost, ok := prices[instanceType+"/"+capacityType]
		return cost, "aws-pricing-api", ok
	}
	nodes := []TopologyNode{
		{Name: "spot", InstanceType: "m7i.large", CapacityType: "spot"},
		{Name: "on-demand", InstanceType: "m7i.large", CapacityType: "on-demand"},
		{Name: "unknown", InstanceType: "m7i.large"},
		{Name: "reserved", InstanceType: "m7i.large", CapacityType: "reserved"},
		{Name: "no Spot price", InstanceType: "c7i.large", CapacityType: "on-demand"},
		{Name: "no price", InstanceType: "mystery.metal", CapacityType: "spot"},
	}
	attachTopologyCost(nodes, price)

	attachOtherCapacity(nodes, otherCapacityPrices(nodes, price, time.Minute), nil)

	if o := nodes[0].OtherCapacity; o == nil || o.CapacityType != "on-demand" || o.CostPerHour != 0.1 {
		t.Errorf("spot node = %+v, want on-demand at 0.1", o)
	}
	if o := nodes[1].OtherCapacity; o == nil || o.CapacityType != "spot" || o.CostPerHour != 0.04 {
		t.Errorf("on-demand node = %+v, want spot at 0.04", o)
	}
	for _, n := range nodes[2:] {
		if n.OtherCapacity != nil {
			t.Errorf("%s = %+v, want nothing to compare with", n.Name, n.OtherCapacity)
		}
	}
}

func TestOtherCapacityPricesDoesNotWaitForSlowPrices(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	defer close(release)
	price := func(string, string) (float64, string, bool) {
		<-release
		return 1, "aws-pricing-api", true
	}
	cost := 0.04
	nodes := []TopologyNode{{InstanceType: "m7i.large", CapacityType: "spot", CostPerHour: &cost}}

	attachOtherCapacity(nodes, otherCapacityPrices(nodes, price, time.Millisecond), nil)

	if nodes[0].OtherCapacity != nil {
		t.Errorf("late price = %+v, want none yet", nodes[0].OtherCapacity)
	}
}
