package footprint

import (
	"math"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func seconds(rows []ShareRow, model string) float64 {
	var t float64
	for _, r := range rows {
		if r.Model == model {
			t += r.Seconds
		}
	}
	return t
}

func TestSample(t *testing.T) {
	at := time.Date(2026, 3, 17, 23, 59, 30, 0, time.UTC)
	// Two 80 GiB GPUs on one node, shared through HAMi; a second GPU node
	// with nothing on it; a node of another type holding one whole GPU of
	// two without HAMi.
	nodes := []GPUNode{
		{Name: "gpu-a", InstanceType: "GPU-LARGE-2", Zone: "zone-2", GPUMemMiB: 160000, GPUCount: 2},
		{Name: "gpu-b", InstanceType: "GPU-LARGE-2", Zone: "zone-2", GPUMemMiB: 160000, GPUCount: 2},
		{Name: "gpu-c", InstanceType: "GPU-SMALL-2", Zone: "zone-1", GPUCount: 2},
	}
	pods := []ModelPod{
		{Node: "gpu-a", Model: "chat", GPUMemMiB: 120000},
		{Node: "gpu-a", Model: "embed", GPUMemMiB: 20000},
		{Node: "gpu-a", Model: "", GPUMemMiB: 4000},
		{Node: "gpu-c", Model: "ocr", GPUs: 1},
		{Node: "gone", Model: "ghost", GPUMemMiB: 80000},
		{Node: "gpu-b", Model: "no-gpu"},
	}
	rows := Sample(nodes, pods, 60, at)
	for _, r := range rows {
		if r.Day != "2026-03-17" {
			t.Fatalf("day = %q", r.Day)
		}
	}
	// Capacity: both large nodes count, used or not.
	var large, small float64
	for _, r := range rows {
		if r.Model == "" && r.InstanceType == "GPU-LARGE-2" && r.Zone == "zone-2" {
			large = r.Seconds
		}
		if r.Model == "" && r.InstanceType == "GPU-SMALL-2" {
			small = r.Seconds
		}
	}
	if large != 120 || small != 60 {
		t.Fatalf("capacity large=%v small=%v", large, small)
	}
	if !near(seconds(rows, "chat"), 45) || !near(seconds(rows, "embed"), 7.5) || !near(seconds(rows, UnknownModel), 1.5) {
		t.Fatalf("HAMi shares = %+v", rows)
	}
	if !near(seconds(rows, "ocr"), 30) {
		t.Fatalf("whole-GPU share = %v", seconds(rows, "ocr"))
	}
	if seconds(rows, "ghost") != 0 || seconds(rows, "no-gpu") != 0 {
		t.Fatalf("pods off a GPU node or holding no GPU must add nothing: %+v", rows)
	}

	// Overcommitted GPU memory is scaled to the node.
	over := Sample(nodes[:1], []ModelPod{
		{Node: "gpu-a", Model: "a", GPUMemMiB: 160000},
		{Node: "gpu-a", Model: "b", GPUMemMiB: 160000},
	}, 60, at)
	if !near(seconds(over, "a"), 30) || !near(seconds(over, "b"), 30) {
		t.Fatalf("overcommit = %+v", over)
	}
	if Sample(nodes, pods, 0, at) != nil {
		t.Fatal("no elapsed time must give no rows")
	}
}

func TestAttribute(t *testing.T) {
	skuOf := func(instanceType, zone string) string {
		if instanceType == "" {
			return ""
		}
		return "/gpu/" + instanceType + "/" + zone
	}
	gpu := "/gpu/GPU-LARGE-2/zone-2"
	rows := []Row{
		// No placement recorded yet on the 1st.
		{Day: "2026-03-01", SKU: gpu, Category: "instances", KgCO2e: 1, M3Water: 0.01},
		{Day: "2026-03-02", SKU: gpu, Category: "instances", KgCO2e: 2, M3Water: 0.02},
		{Day: "2026-03-03", SKU: gpu, Category: "instances", KgCO2e: 4, M3Water: 0.04},
		// Not a GPU instance type the cluster runs: left out entirely.
		{Day: "2026-03-02", SKU: "/storage/block/zone-2", Category: "block_storage", KgCO2e: 9},
	}
	key := func(model string) ShareKey {
		return ShareKey{InstanceType: "GPU-LARGE-2", Zone: "zone-2", Model: model}
	}
	shares := []ShareRow{
		{Day: "2026-03-02", ShareKey: key(""), Seconds: 1000},
		{Day: "2026-03-02", ShareKey: key("chat"), Seconds: 500},
		{Day: "2026-03-02", ShareKey: key("embed"), Seconds: 250},
		{Day: "2026-03-03", ShareKey: key(""), Seconds: 2000},
		{Day: "2026-03-03", ShareKey: key("chat"), Seconds: 2000},
	}
	r := Attribute(rows, shares, skuOf)
	if r.Total.KgCO2e != 7 || len(r.SKUs) != 1 || r.SKUs[0] != gpu || r.FirstDay != "2026-03-02" {
		t.Fatalf("total=%+v skus=%v firstDay=%q", r.Total, r.SKUs, r.FirstDay)
	}
	if r.Unattributed.KgCO2e != 1 || !near(r.Idle.KgCO2e, 0.5) {
		t.Fatalf("unattributed=%+v idle=%+v", r.Unattributed, r.Idle)
	}
	if len(r.ByModel) != 2 || r.ByModel[0].Model != "chat" || !near(r.ByModel[0].KgCO2e, 5) || !near(r.ByModel[0].M3Water, 0.05) {
		t.Fatalf("byModel = %+v", r.ByModel)
	}
	if !near(r.ByModel[1].KgCO2e, 0.5) {
		t.Fatalf("embed = %+v", r.ByModel[1])
	}
	// Shares of the capacity over the days that could be split.
	if !near(r.ByModel[0].GPUShare, 2500.0/3000) || !near(r.ByModel[1].GPUShare, 250.0/3000) {
		t.Fatalf("gpu shares = %+v", r.ByModel)
	}
	// The parts add up to the provider's figure.
	sum := r.Idle.KgCO2e + r.Unattributed.KgCO2e
	for _, m := range r.ByModel {
		sum += m.KgCO2e
	}
	if !near(sum, r.Total.KgCO2e) {
		t.Fatalf("parts add up to %v, total %v", sum, r.Total.KgCO2e)
	}

	// Model time above the capacity (rounding between samples) cannot make
	// the parts exceed the provider's figure.
	over := Attribute(rows[1:2], []ShareRow{
		{Day: "2026-03-02", ShareKey: key(""), Seconds: 100},
		{Day: "2026-03-02", ShareKey: key("chat"), Seconds: 130},
	}, skuOf)
	if !near(over.ByModel[0].KgCO2e, 2) || over.Idle.KgCO2e != 0 {
		t.Fatalf("over capacity = %+v", over)
	}

	empty := Attribute(rows, nil, skuOf)
	if empty.ByModel == nil || empty.Total.KgCO2e != 0 || empty.FirstDay != "" {
		t.Fatalf("no shares = %+v", empty)
	}
}

func TestMemStoreShares(t *testing.T) {
	m := NewMemStore(10 * 24 * time.Hour)
	m.now = func() time.Time { return time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC) }
	k := ShareKey{InstanceType: "GPU-LARGE-2", Zone: "zone-2", Model: "chat"}
	if rows, first, _ := m.Shares("2026-03-01", "2026-03-31"); rows != nil || first != "" {
		t.Fatalf("empty = %v %q", rows, first)
	}
	_ = m.AddShares([]ShareRow{{Day: "2026-03-18", ShareKey: k, Seconds: 60}})
	_ = m.AddShares([]ShareRow{{Day: "2026-03-18", ShareKey: k, Seconds: 30}, {Day: "2026-03-19", ShareKey: k, Seconds: 10}, {Day: "2026-03-01", ShareKey: k, Seconds: 5}})
	rows, first, _ := m.Shares("2026-03-18", "2026-03-18")
	if len(rows) != 1 || rows[0].Seconds != 90 || first != "2026-03-18" {
		t.Fatalf("rows=%+v first=%q", rows, first)
	}
}

func TestScalewayInstanceSKU(t *testing.T) {
	s := &Scaleway{}
	if got := s.InstanceSKU("GPU-TYPE-2-80G", "fr-par-2"); got != "/instance/server/gpu_type_2_80g/fr-par-2" {
		t.Fatalf("sku = %q", got)
	}
	if s.InstanceSKU("", "fr-par-2") != "" || s.InstanceSKU("X", "") != "" {
		t.Fatal("an incomplete node must have no SKU")
	}
}
