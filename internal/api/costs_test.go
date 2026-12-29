package api

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func costNode(pool string, monthly float64, pods ...TopologyPod) TopologyNode {
	hourly := monthly / hoursPerMonth
	return TopologyNode{
		Name: "node", NodePool: pool, CostPerHour: &hourly, CostSource: "aws-pricing-api", Pods: pods,
		CPUUsage: &kubernetes.NodeUsage{Allocatable: 10}, MemoryUsage: &kubernetes.NodeUsage{Allocatable: 100},
	}
}

func costPod(namespace, workload string, cpu, memory float64, used *usage.PodUsage) TopologyPod {
	return TopologyPod{
		Name: workload + "-1", Namespace: namespace, WorkloadName: workload, WorkloadType: "deployment",
		Requests: TopologyPodResources{CPUCores: cpu, MemoryGiB: memory}, Usage: used,
	}
}

func namespaceCost(t *testing.T, r *CostReport, name string) NamespaceCost {
	t.Helper()
	for _, ns := range r.Namespaces {
		if ns.Name == name {
			return ns
		}
	}
	t.Fatalf("no namespace %s in %+v", name, r.Namespaces)
	return NamespaceCost{}
}

// checkCosts checks that every amount is counted once.
func checkCosts(t *testing.T, r *CostReport) {
	t.Helper()
	parts := r.FreePerMonth + r.UnusedVolumesPerMonth + r.UnsplitPerMonth
	for _, ns := range r.Namespaces {
		parts += ns.CostPerMonth
		sum := 0.0
		for _, w := range ns.Workloads {
			sum += w.CostPerMonth
			if !near(w.CostPerMonth, w.NodesPerMonth+w.StoragePerMonth) {
				t.Errorf("%s/%s: %v is not nodes %v + storage %v", ns.Name, w.Name, w.CostPerMonth, w.NodesPerMonth, w.StoragePerMonth)
			}
		}
		if !near(sum, ns.CostPerMonth) {
			t.Errorf("%s: workloads add up to %v of %v", ns.Name, sum, ns.CostPerMonth)
		}
	}
	if !near(parts, r.CostPerMonth) || !near(r.CostPerMonth, r.NodesPerMonth+r.StoragePerMonth) {
		t.Errorf("parts add up to %v of %v", parts, r.CostPerMonth)
	}
	if held := r.UsedPerMonth + r.IdlePerMonth + r.GPUIdlePerMonth + r.UnmeasuredPerMonth; !near(held+r.FreePerMonth+r.UnusedVolumesPerMonth+r.UnsplitPerMonth, r.CostPerMonth) {
		t.Errorf("split adds up to %v", held)
	}
}

func TestBuildCostsNodes(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100,
		costPod("shop", "web", 4, 20, &usage.PodUsage{CPUCores: 1, MemoryGiB: 10}),  // holds 30%, uses 10%
		costPod("shop", "burst", 1, 10, &usage.PodUsage{CPUCores: 2, MemoryGiB: 5}), // uses more CPU than it requests: 15%
		costPod("other", "quiet", 2, 0, nil),                                        // 10%, not measured
	)}, nil)
	checkCosts(t, r)
	shop := namespaceCost(t, r, "shop")
	if !near(shop.CostPerMonth, 45) || !near(shop.UsedPerMonth, 22.5) || !near(shop.IdlePerMonth, 22.5) || shop.Workloads[0].Name != "web" {
		t.Errorf("shop = %+v", shop)
	}
	if other := namespaceCost(t, r, "other"); !near(other.UnmeasuredPerMonth, 10) || other.UsedPerMonth != 0 || other.IdlePerMonth != 0 {
		t.Errorf("other = %+v", other)
	}
	if !near(r.FreePerMonth, 45) || len(r.FreeRoom) != 1 || r.FreeRoom[0].NodePool != "general" || !near(r.FreeRoom[0].PoolPerMonth, 100) {
		t.Errorf("free = %v, %+v", r.FreePerMonth, r.FreeRoom)
	}
}

func TestBuildCostsFullNodeIsNotOversold(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100,
		costPod("a", "a", 10, 100, &usage.PodUsage{CPUCores: 5, MemoryGiB: 50}),
		costPod("b", "b", 1, 1, &usage.PodUsage{CPUCores: 10, MemoryGiB: 100}),
	)}, nil)
	checkCosts(t, r)
	if a := namespaceCost(t, r, "a"); !near(a.CostPerMonth, 50) || !near(a.UsedPerMonth, 25) || r.FreePerMonth != 0 {
		t.Errorf("a = %+v, free %v", a, r.FreePerMonth)
	}
}

func TestBuildCostsGPUNode(t *testing.T) {
	model := costPod("models", "llm", 1, 1, &usage.PodUsage{CPUCores: 9, MemoryGiB: 90})
	model.Requests.GPU, model.Requests.GPUMemMiB = 1, 30
	agent := costPod("system", "agent", 1, 1, &usage.PodUsage{CPUCores: 1})
	n := costNode("gpu", 1000, model, agent)
	n.GPUCapacity, n.GPUMemTotalMiB = 2, 120
	whole := costPod("models", "whole", 1, 1, nil)
	whole.Requests.GPU = 1
	plain := costNode("gpu", 100, whole)
	plain.GPUCapacity = 4

	r := buildCosts([]TopologyNode{n, plain}, nil)
	checkCosts(t, r)
	models := namespaceCost(t, r, "models")
	// A quarter of the GPU memory, and one GPU of four. CPU says nothing about
	// how much of a GPU is used.
	if !near(models.CostPerMonth, 275) || !near(models.UnmeasuredPerMonth, 275) || !near(models.Workloads[0].GPUNodesPerMonth, 250) {
		t.Errorf("models = %+v", models)
	}
	if w := models.Workloads[0]; w.GPUs != 1 || !near(w.GPUMemoryGiB, 30.0/1024) {
		t.Errorf("GPU of the model = %+v", w.WorkloadUse)
	}
	if got := useText(WorkloadUse{GPUs: 1, GPUMemoryGiB: 24}); got != ", holds 24.0 GiB of GPU memory" {
		t.Errorf("useText of a shared card = %q", got)
	}
	if got := useText(WorkloadUse{GPUs: 2}); got != ", holds 2 GPUs" {
		t.Errorf("useText of whole cards = %q", got)
	}
	if system := namespaceCost(t, r, "system"); system.CostPerMonth != 0 {
		t.Errorf("system = %+v", system)
	}
}

func TestBuildCostsGPUsThatDidNothing(t *testing.T) {
	model := costPod("models", "llm", 1, 1, nil)
	model.Requests.GPU = 1
	agent := costPod("system", "agent", 1, 1, nil)
	n := costNode("gpu", 1000, model, agent)
	busy := 10.0
	n.GPUCapacity, n.GPUBusyPercent = 2, &busy

	r := buildCosts([]TopologyNode{n}, nil)
	checkCosts(t, r)
	if m := namespaceCost(t, r, "models"); !near(m.CostPerMonth, 500) || !near(m.UsedPerMonth, 50) || !near(m.GPUIdlePerMonth, 450) || m.IdlePerMonth != 0 || m.UnmeasuredPerMonth != 0 {
		t.Errorf("models = %+v", m)
	}
	if !near(r.FreePerMonth, 500) {
		t.Errorf("free = %v", r.FreePerMonth)
	}
	money := func(v float64) string { return fmt.Sprintf("$%.0f", v) }
	if got := splitText(r.CostSplit, money); got != "$50 really used, $450 for GPUs while they did nothing" {
		t.Errorf("splitText = %q", got)
	}

	text, err := costsText(r, nil, "models", "$", func(p string) string { return p })
	if err != nil || !strings.Contains(text, "What each workload did with them is not measured") {
		t.Errorf("costsText = %q, %v", text, err)
	}

	// More pods than GPUs share them, and never use more than the node.
	for _, name := range []string{"b", "c", "d"} {
		p := costPod("models", name, 1, 1, nil)
		p.Requests.GPU = 1
		n.Pods = append(n.Pods, p)
	}
	busy = 120
	r = buildCosts([]TopologyNode{n}, nil)
	checkCosts(t, r)
	if !near(r.UsedPerMonth, 1000) || r.GPUIdlePerMonth != 0 || r.FreePerMonth != 0 {
		t.Errorf("full = %+v", r.CostSplit)
	}
}

func TestBuildCostsStorage(t *testing.T) {
	storage := testStorage()
	for i := range storage.Volumes {
		if storage.Volumes[i].Name == "db" {
			storage.Volumes[i].Workloads = []string{"db", "backup"}
		}
	}
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "db", 1, 10, nil))}, storage)
	checkCosts(t, r)
	shop := namespaceCost(t, r, "shop")
	// The two workloads on the $10 volume, 10% full, pay $5 each.
	db := shop.Workloads[0]
	if db.Name != "db" || !near(db.StoragePerMonth, 5) || !near(db.NodesPerMonth, 10) || !near(db.UsedPerMonth, 0.5) || !near(db.UnmeasuredPerMonth, 10) {
		t.Errorf("db = %+v", db)
	}
	if shop.UnusedVolumes != 2 || !near(shop.UnusedVolumesPerMonth, 5) || r.UnpricedVolumes != 1 {
		t.Errorf("shop = %+v, unpriced %d", shop, r.UnpricedVolumes)
	}
}

func TestBuildCostsUnknown(t *testing.T) {
	noPrice := costNode("general", 1, costPod("a", "a", 1, 1, nil))
	noPrice.CostPerHour = nil
	noSize := costNode("general", 50, costPod("a", "a", 1, 1, nil))
	noSize.CPUUsage = nil
	guessed := costNode("", 10)
	guessed.CostSource = "spot-estimate"
	r := buildCosts([]TopologyNode{noPrice, noSize, guessed}, nil)
	checkCosts(t, r)
	if r.UnpricedNodes != 1 || !near(r.UnsplitPerMonth, 50) || r.EstimatedPriceNodes != 1 || !near(r.FreePerMonth, 10) || len(r.Notes) != 2 {
		t.Errorf("report = %+v", r)
	}
	if r.Notes[0] != "1 node has no known price and is left out." {
		t.Errorf("note = %q", r.Notes[0])
	}
}

// blockedUsage answers when its channel is closed.
type blockedUsage chan struct{}

func (blockedUsage) Name() string { return "prometheus" }
func (b blockedUsage) Fetch(context.Context) (*usage.Snapshot, error) {
	<-b
	return &usage.Snapshot{Source: "prometheus", Window: "a day"}, nil
}

// The costs do not wait for what pods use: they say that it is on its way.
func TestCostsBeforeUsage(t *testing.T) {
	s := mcpTestServer(t)
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.recommender = nil
	answer := make(blockedUsage)
	s.usage = usage.NewCollector(time.Minute, answer)
	r, err := s.costReport(context.Background())
	if err != nil || !r.UsageLoading || !strings.Contains(strings.Join(r.Notes, " "), "still being read") {
		t.Fatalf("while it is read: %+v, %v", r, err)
	}
	close(answer)
	s.awaitUsage(context.Background())
	r, err = s.costReport(context.Background())
	if err != nil || r.UsageLoading || r.UsageSource != "prometheus" {
		t.Errorf("once read: %+v, %v", r, err)
	}
}

func TestNoUsageNote(t *testing.T) {
	if note := noUsageNote(&config.Config{PrometheusURL: "http://prometheus"}); !strings.Contains(note, "not answered in time") {
		t.Errorf("note = %q", note)
	}
	if note := noUsageNote(&config.Config{}); !strings.Contains(note, "PROMETHEUS_URL") {
		t.Errorf("note = %q", note)
	}
}

func TestBuildCostsUse(t *testing.T) {
	priced := costNode("general", 100, costPod("shop", "db", 2, 8, &usage.PodUsage{CPUCores: 0.5, MemoryGiB: 6}), costPod("shop", "db", 2, 8, nil))
	noPrice := costNode("general", 100, costPod("shop", "db", 1, 4, &usage.PodUsage{CPUCores: 0.25, MemoryGiB: 1}), costPod("lab", "test", 1, 1, nil))
	noPrice.CostPerHour = nil
	r := buildCosts([]TopologyNode{priced, noPrice}, testStorage())
	checkCosts(t, r)

	// Everything it requests and uses counts, with or without a price.
	db := namespaceCost(t, r, "shop").Workloads[0]
	if db.Name != "db" || db.Pods != 3 || db.Unpriced != 1 || !near(db.CPURequested, 5) || !near(db.MemoryRequested, 20) {
		t.Errorf("db = %+v", db)
	}
	if db.MeasuredPods != 2 || !near(db.CPUUsed, 0.75) || !near(db.MeasuredCPURequested, 3) || !near(db.MemoryUsed, 7) || !near(db.MeasuredMemoryRequested, 12) {
		t.Errorf("db measured = %+v", db.WorkloadUse)
	}
	if db.Volumes != 1 || !near(db.VolumeGiB, 100) || !near(db.MeasuredVolumeGiB, 100) || math.Abs(db.VolumeUsedGiB-10) > 1e-9 {
		t.Errorf("db volumes = %+v", db.WorkloadUse)
	}
	lab := namespaceCost(t, r, "lab")
	if lab.CostPerMonth != 0 || len(lab.Workloads) != 1 || lab.Workloads[0].Unpriced != 1 {
		t.Errorf("lab = %+v", lab)
	}
	for _, w := range namespaceCost(t, r, "shop").Workloads {
		if w.Name == "web" && (w.Volumes != 1 || w.Unpriced != 1 || w.MeasuredVolumeGiB != 0) { // a volume without a price
			t.Errorf("web = %+v", w)
		}
	}
}

func TestGPUCosts(t *testing.T) {
	gpuNode := func(name string, gpus, monthly float64) TopologyNode {
		n := costNode("gpu", monthly)
		n.Name, n.GPUCapacity = name, gpus
		return n
	}
	nodes := []TopologyNode{gpuNode("a", 1, 100), gpuNode("b", 3, 300), gpuNode("c", 4, 400), costNode("general", 50)}
	attachTopologyUsage(nodes, &usage.Snapshot{GPUBusy: map[string]float64{"a": 80, "b": 0, "node": 50}})
	if nodes[3].GPUBusyPercent != nil {
		t.Error("a node without GPUs has busy GPUs")
	}
	r := buildCosts(nodes, nil)
	g := r.GPU
	if g == nil || g.Nodes != 3 || g.MeasuredNodes != 2 || !near(g.GPUs, 8) || !near(g.CostPerMonth, 800) || g.BusyPercent == nil || !near(*g.BusyPercent, 20) {
		t.Fatalf("gpu = %+v", g)
	}
	text, _ := costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "$800 of it is for 3 GPU nodes with 8 GPUs. Measured: the GPUs worked 20% of the time in the last 24 hours. That is of 2 of the nodes.")

	*g.BusyPercent = 0
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "worked less than 1% of the time")
	g.BusyPercent = nil
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "How much they work is not measured")
	if buildCosts(nodes[3:], nil).GPU != nil {
		t.Error("GPU costs without a GPU node")
	}
}

func TestFreeRoomNamesNodeGroups(t *testing.T) {
	group := func(name string, monthly float64) TopologyNode {
		n := costNode("", monthly)
		n.NodeGroup = name
		return n
	}
	r := buildCosts([]TopologyNode{group("gpu", 100), group("general", 10), group("general", 10), costNode("gpu", 10)}, nil)
	checkCosts(t, r)
	if len(r.FreeRoom) != 3 || r.FreeRoom[1].NodeGroup != "general" || r.FreeRoom[1].Nodes != 2 {
		t.Fatalf("free room = %+v", r.FreeRoom)
	}
	got := []string{poolText(r.FreeRoom[0]), poolText(r.FreeRoom[2]), poolText(FreeRoom{})}
	if want := []string{"node group gpu", "gpu", "nodes without a NodePool"}; !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	// The history keeps them together, as it did before they had a name.
	free := map[string]float64{}
	for _, row := range costRows(r, time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC), hoursPerMonth*time.Hour) {
		if row.Kind == costhistory.Free {
			free[row.Name] += row.Cost
		}
	}
	if !near(free[""], 120) || !near(free["gpu"], 10) || len(free) != 2 {
		t.Errorf("history = %v", free)
	}
}

func TestAttachPodCost(t *testing.T) {
	cpu, memory := &kubernetes.NodeUsage{Allocatable: 4}, &kubernetes.NodeUsage{Allocatable: 16}
	nodes := []TopologyNode{
		{CostPerHour: of(1.0), CPUUsage: cpu, MemoryUsage: memory, Pods: []TopologyPod{
			{Requests: TopologyPodResources{CPUCores: 2, MemoryGiB: 4}},                                                      // (1/2 + 1/4) / 2
			{Requests: TopologyPodResources{CPUCores: 1, MemoryGiB: 0}, Usage: &usage.PodUsage{CPUCores: 0.1, MemoryGiB: 4}}, // uses more memory than it requests
		}},
		{CostPerHour: of(1.0), GPUCapacity: 2, Pods: []TopologyPod{{Requests: TopologyPodResources{GPU: 1}}, {Requests: TopologyPodResources{CPUCores: 1}}}},
		{CPUUsage: cpu, MemoryUsage: memory, Pods: []TopologyPod{{}}}, // no price
		{CostPerHour: of(1.0), Pods: []TopologyPod{{}}},               // unknown size
	}
	attachPodCost(nodes)
	for _, c := range []struct {
		node, pod int
		want      float64
	}{{0, 0, 0.375 * 730}, {0, 1, 0.25 * 730}, {1, 0, 365}} {
		if got := nodes[c.node].Pods[c.pod].CostPerMonth; got == nil || math.Abs(*got-c.want) > 1e-9 {
			t.Errorf("node %d pod %d: %v, want %v", c.node, c.pod, got, c.want)
		}
	}
	for _, p := range []TopologyPod{nodes[1].Pods[1], nodes[2].Pods[0], nodes[3].Pods[0]} {
		if p.CostPerMonth != nil {
			t.Errorf("a cost for a pod without one: %v", *p.CostPerMonth)
		}
	}
}
