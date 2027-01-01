package api

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	costsCacheTTL = time.Minute
	costsTimeout  = 90 * time.Second
	// costsMaxPods is per node: a pod left out would look like free room.
	costsMaxPods = 100000
)

// CostSplit is an amount per month and what it pays for. The four parts add
// up to CostPerMonth.
type CostSplit struct {
	CostPerMonth float64 `json:"costPerMonth"`
	// UsedPerMonth pays for CPU, memory and disk that are really used, and for
	// the time that held GPUs worked.
	UsedPerMonth float64 `json:"usedPerMonth"`
	// IdlePerMonth pays for what is requested, or the size of a volume, and
	// not used.
	IdlePerMonth float64 `json:"idlePerMonth"`
	// GPUIdlePerMonth pays for GPUs that pods hold, for the time they did
	// nothing. It is apart from IdlePerMonth because a loaded model needs its
	// GPU between requests too: requesting less is not the way to save it.
	GPUIdlePerMonth float64 `json:"gpuIdlePerMonth"`
	// UnmeasuredPerMonth is held, and nothing says how much of it is used.
	UnmeasuredPerMonth float64 `json:"unmeasuredPerMonth"`
}

func (c *CostSplit) add(o CostSplit) {
	c.CostPerMonth += o.CostPerMonth
	c.UsedPerMonth += o.UsedPerMonth
	c.IdlePerMonth += o.IdlePerMonth
	c.GPUIdlePerMonth += o.GPUIdlePerMonth
	c.UnmeasuredPerMonth += o.UnmeasuredPerMonth
}

// WorkloadUse is what the pods of a workload request and really use, added up.
// It does not need a price.
type WorkloadUse struct {
	CPURequested    float64 `json:"cpuRequested"`    // cores
	MemoryRequested float64 `json:"memoryRequested"` // GiB
	GPUs            float64 `json:"gpus,omitempty"`
	// GPUMemoryGiB is what its pods claim of cards they share (HAMi): the
	// price of the node is split by it. 0 when they take whole GPUs.
	GPUMemoryGiB float64 `json:"gpuMemoryGiB,omitempty"`
	// MeasuredPods have a reading. The figures below are about them: the use,
	// and what they request.
	MeasuredPods            int     `json:"measuredPods"`
	CPUUsed                 float64 `json:"cpuUsed"`
	MemoryUsed              float64 `json:"memoryUsed"`
	MeasuredCPURequested    float64 `json:"measuredCpuRequested"`
	MeasuredMemoryRequested float64 `json:"measuredMemoryRequested"`
	// A volume that several workloads mount counts in each, and its size is
	// split between them.
	Volumes           int     `json:"volumes,omitempty"`
	VolumeGiB         float64 `json:"volumeGiB,omitempty"`
	MeasuredVolumeGiB float64 `json:"measuredVolumeGiB,omitempty"`
	VolumeUsedGiB     float64 `json:"volumeUsedGiB,omitempty"`
}

func (u *WorkloadUse) addPod(p TopologyPod) {
	u.CPURequested += p.Requests.CPUCores
	u.MemoryRequested += p.Requests.MemoryGiB
	u.GPUs += p.Requests.GPU
	u.GPUMemoryGiB += p.Requests.GPUMemMiB / 1024
	if p.Usage == nil {
		return
	}
	u.MeasuredPods++
	u.CPUUsed += p.Usage.CPUCores
	u.MemoryUsed += p.Usage.MemoryGiB
	u.MeasuredCPURequested += p.Requests.CPUCores
	u.MeasuredMemoryRequested += p.Requests.MemoryGiB
}

func (u *WorkloadUse) addVolume(v StorageVolume, mounts float64) {
	u.Volumes++
	u.VolumeGiB += v.SizeGiB / mounts
	if v.UsedPercent != nil {
		u.MeasuredVolumeGiB += v.SizeGiB / mounts
		u.VolumeUsedGiB += v.SizeGiB * *v.UsedPercent / 100 / mounts
	}
}

// WorkloadCost is the share of the nodes and volumes a workload holds.
type WorkloadCost struct {
	CostSplit
	WorkloadUse
	Name             string  `json:"name"`
	Type             string  `json:"type,omitempty"`
	Pods             int     `json:"pods"`
	NodesPerMonth    float64 `json:"nodesPerMonth"`
	StoragePerMonth  float64 `json:"storagePerMonth"`
	GPUNodesPerMonth float64 `json:"gpuNodesPerMonth,omitempty"` // part of NodesPerMonth
	// Unpriced is how many of its pods and volumes have no cost, because the
	// price or the size of the node, or the price of the volume, is not known.
	Unpriced int `json:"unpriced,omitempty"`
	// Quiet is set when its pods hardly got any traffic for days.
	Quiet *QuietTime `json:"quiet,omitempty"`
	// Keeps is the nodes that could go without this workload, on top of those
	// that could go already (CostReport.Spare). nil when there are none, or it was not looked at.
	Keeps *NodesToSpare `json:"keeps,omitempty"`
	// heldIn is NodesPerMonth by poolKey, for the history.
	heldIn map[string]float64
}

// NamespaceCost adds up the workloads of a namespace and its volumes that no
// pod mounts.
type NamespaceCost struct {
	CostSplit
	Name                  string  `json:"name"`
	UnusedVolumes         int     `json:"unusedVolumes"`
	UnusedVolumesPerMonth float64 `json:"unusedVolumesPerMonth"` // not in the split
	// LoadBalancers have a price, and are not in the split either.
	LoadBalancers         int            `json:"loadBalancers,omitempty"`
	LoadBalancersPerMonth float64        `json:"loadBalancersPerMonth,omitempty"`
	InternetPerMonth      float64        `json:"internetPerMonth,omitempty"` // of its routes, not in the split
	Workloads             []WorkloadCost `json:"workloads"`
}

// FreeRoom is what the nodes of a NodePool, or of a node group without
// Karpenter, cost beyond what their pods hold.
type FreeRoom struct {
	NodePool     string  `json:"nodePool"`            // empty for nodes without one
	NodeGroup    string  `json:"nodeGroup,omitempty"` // the provider's, for nodes without a NodePool
	Nodes        int     `json:"nodes"`
	CostPerMonth float64 `json:"costPerMonth"`
	PoolPerMonth float64 `json:"poolPerMonth"` // what the pool costs in all
}

// SpotGuess is the Spot nodes whose price is not known. Together they are a
// large part of the month, so the guess decides what the month looks like.
type SpotGuess struct {
	Nodes        int     `json:"nodes"`
	CostPerMonth float64 `json:"costPerMonth"` // as counted
	SharePercent int     `json:"sharePercent"` // of the on-demand price they are taken to cost
	LowPercent   int     `json:"lowPercent"`   // what most types cost
	HighPercent  int     `json:"highPercent"`
	// What the whole cluster costs if they cost that.
	LowPerMonth  float64 `json:"lowPerMonth"`
	HighPerMonth float64 `json:"highPerMonth"`
	// MarketOff is true when no source of Spot prices is configured.
	MarketOff bool `json:"marketOff,omitempty"`
}

// spotGuess is nil when the guess hardly moves the month.
func spotGuess(nodes int, cost, total float64) *SpotGuess {
	onDemand := cost / awspricing.SpotDiscountFactor
	low, high := onDemand*awspricing.SpotShareLow, onDemand*awspricing.SpotShareHigh
	if nodes == 0 || high-low < total*minPaceShare {
		return nil
	}
	whole := func(share float64) int { return int(math.Round(share * 100)) }
	return &SpotGuess{
		Nodes: nodes, CostPerMonth: cost, LowPerMonth: total - cost + low, HighPerMonth: total - cost + high,
		SharePercent: whole(awspricing.SpotDiscountFactor), LowPercent: whole(awspricing.SpotShareLow), HighPercent: whole(awspricing.SpotShareHigh),
	}
}

// CostReport is a month of the cluster at its current size, by who holds it.
// CostPerMonth = the namespaces + free room + volumes no pod mounts +
// load balancers + internet traffic + UnsplitPerMonth.
type CostReport struct {
	CostSplit                     // CostPerMonth is everything; the parts are the workloads'
	Currency              string  `json:"currency"`
	NodesPerMonth         float64 `json:"nodesPerMonth"`
	StoragePerMonth       float64 `json:"storagePerMonth"`
	FreePerMonth          float64 `json:"freePerMonth"`
	UnusedVolumesPerMonth float64 `json:"unusedVolumesPerMonth"`
	UnsplitPerMonth       float64 `json:"unsplitPerMonth"` // nodes of unknown size
	// InternetPerMonth is what routes answered to the internet, where that is
	// measured. The free GB of the account are not taken off.
	InternetPerMonth float64      `json:"internetPerMonth"`
	Network          *NetworkCost `json:"network,omitempty"` // nil until it is read, or without Prometheus
	// LoadBalancersPerMonth is their price per hour; traffic is not in it.
	LoadBalancersPerMonth float64            `json:"loadBalancersPerMonth"`
	LoadBalancers         []LoadBalancerCost `json:"loadBalancers,omitempty"`
	prices                []unitPrice        // of nodes and load balancers, for the history
	balancersUnknown      bool               // some could not be read or have no price
	Nodes                 int                `json:"nodes"`
	UnpricedNodes         int                `json:"unpricedNodes"`
	UnpricedVolumes       int                `json:"unpricedVolumes"`
	EstimatedPriceNodes   int                `json:"estimatedPriceNodes"` // price is not a list or market price
	SpotGuess             *SpotGuess         `json:"spotGuess,omitempty"`
	// NewNodes started in the last 24 hours, and NewNodesPerMonth is what they
	// count for in NodesPerMonth, as if they ran all month.
	NewNodes         int     `json:"newNodes"`
	NewNodesPerMonth float64 `json:"newNodesPerMonth"`
	// Recorded is what the last whole days cost, with the nodes that came and
	// went. It is nil until a day is recorded.
	Recorded *CostPeriod `json:"recorded,omitempty"`
	// GPUPace corrects the GPU part for nodes that do not run all day.
	GPUPace    *GPUPace        `json:"gpuPace,omitempty"`
	Namespaces []NamespaceCost `json:"namespaces"`
	FreeRoom   []FreeRoom      `json:"freeRoom"`
	// Spare is the nodes that could go already: their pods fit on the others.
	// Jobs are left out. nil when there are none, or it was not looked at.
	Spare *NodesToSpare `json:"spare,omitempty"`
	// GPU is nil without GPU nodes that have a price. It is part of
	// NodesPerMonth, not another amount.
	GPU           *GPUCost `json:"gpu,omitempty"`
	UsageSource   string   `json:"usageSource,omitempty"`
	UsageWindow   string   `json:"usageWindow,omitempty"`
	UsageLoading  bool     `json:"usageLoading"` // still being read, ask again soon
	Notes         []string `json:"notes"`
	PricesLoading bool     `json:"pricesLoading"`
	CheckedAt     string   `json:"checkedAt"`
	// Refreshing says that this is the last answer, of CheckedAt, and that a
	// new one is being worked out: ask again in some seconds.
	Refreshing bool `json:"refreshing,omitempty"`
	// carbon is the footprint of the same nodes, split the same way
	// (/footprint/workloads). nil when the estimate is off or failed.
	carbon    *CarbonReport
	carbonErr error
	// quietKeeps is the same for all the quiet workloads together.
	quietKeeps     *NodesToSpare
	keepsKnown     bool    // there are nodes of a NodePool or node group to work it out for
	newGPUPerMonth float64 // part of NewNodesPerMonth
	complete       bool    // nodes and volumes could be read and priced
}

// GPUPace is what the GPU nodes cost in a month at the hours they really ran
// in the last days, when that is far from what those of now would cost.
type GPUPace struct {
	GPUHours     float64 `json:"gpuHours"` // measured, added up over the GPUs
	Days         int     `json:"days"`
	CostPerMonth float64 `json:"costPerMonth"` // estimated, at the last known price of a GPU
	NowPerMonth  float64 `json:"nowPerMonth"`  // what the total counts; 0 when no GPU node runs
	// NewPerMonth is the part of newNodesPerMonth that is for GPU nodes.
	NewPerMonth float64 `json:"newPerMonth"`
}

// GPUCost is what the GPU nodes cost, and how much their GPUs work.
type GPUCost struct {
	Nodes        int     `json:"nodes"`
	GPUs         float64 `json:"gpus"`
	CostPerMonth float64 `json:"costPerMonth"`
	// BusyPercent is the share of the last 24 hours that a GPU was running
	// anything, on average over the GPUs of MeasuredNodes. nil without any.
	BusyPercent   *float64 `json:"busyPercent,omitempty"`
	MeasuredNodes int      `json:"measuredNodes"`
}

// usageWait is how long a page waits for what pods use. The first reading after
// a start takes a small Prometheus a while: what is known already is worth
// showing meanwhile, with usageLoading.
const usageWait = 2 * time.Second

// awaitUsage waits longer, for answers that are asked for once and not again.
func (s *Server) awaitUsage(ctx context.Context) {
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	s.usage.Get(ctx)
}

type costsCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	last *CostReport
	kept kept[CostReport]
}

// getCosts godoc
// @Summary      Where the money goes
// @Description  What the nodes and volumes cost in a month at the current size, split by namespace and workload into used, requested and not used, GPUs held while they did nothing, and not measured, with the free room on nodes and the volumes no pod mounts.
// @Tags         cluster
// @Produce      json
// @Success      200  {object}  CostReport
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /costs [get]
func (s *Server) getCosts(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if old := s.costs.kept.old(time.Now(), costsCacheTTL, func() { _, _ = s.costReport(context.Background()) }); old != nil {
		r := *old
		r.Refreshing = true
		c.JSON(200, &r)
		return
	}
	report, err := s.costReport(c.Request.Context())
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, report)
}

func (s *Server) costReport(ctx context.Context) (*CostReport, error) {
	c := &s.costs
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.at) < costsCacheTTL {
		return c.last, nil
	}
	// The result is shared, so one caller going away must not cut it short.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), costsTimeout)
	defer cancel()

	var (
		wg         sync.WaitGroup
		storage    *StorageReport
		storageErr error
		snap       *usage.Snapshot

		balancers      []kubernetes.LoadBalancer
		balancerPrices map[string]float64
		balancerNotes  []string
		balancerErr    error
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		balancers, balancerPrices, balancerNotes, balancerErr = s.loadBalancers(ctx)
	}()
	go func() {
		defer wg.Done()
		storage, storageErr = s.storageReport(ctx)
	}()
	go func() {
		defer wg.Done()
		usageCtx, stop := context.WithTimeout(ctx, usageWait)
		defer stop()
		snap = s.usage.Get(usageCtx)
	}()
	nodes, err := s.buildTopologyNodes(ctx, costsMaxPods)
	if err == nil {
		if price := s.instancePricer(ctx); price != nil {
			attachTopologyCost(nodes, price)
		}
	}
	wg.Wait()
	if err != nil {
		return nil, err
	}
	attachTopologyUsage(nodes, snap)

	r := buildCosts(nodes, storage)
	if s.config.PricesWarning != "" {
		r.Notes = append([]string{s.config.PricesWarning}, r.Notes...)
	}
	addLoadBalancers(r, balancers, balancerPrices)
	r.Notes = append(r.Notes, balancerNotes...)
	r.balancersUnknown = r.balancersUnknown || len(balancerNotes) > 0
	if r.SpotGuess != nil {
		r.SpotGuess.MarketOff = s.spotMarket == nil
	}
	traffic, trafficLoading, _ := s.traffic.get(time.Now())
	_, _, hoursLoading, _ := s.gpuHistory.get(time.Now())
	// After the others: together they are too much for a small Prometheus.
	networkLoading := s.network != nil && (snap == nil || trafficLoading || hoursLoading)
	if !networkLoading {
		var network *NetworkCost
		if network, networkLoading = s.networkCost(ctx, nodes, balancers); network != nil {
			addNetwork(r, network)
		}
	}
	attachQuiet(r, nodes, traffic)
	attachKeeps(r, nodes)
	s.gpuHistory.setPrice(r.GPU)
	hours, perHour, _, _ := s.gpuHistory.get(time.Now())
	r.GPUPace = gpuPace(hours, perHour, r.GPU, time.Now())
	if r.GPUPace != nil {
		r.GPUPace.NewPerMonth = r.newGPUPerMonth
	}
	r.Currency = recommender.Currency(s.config)
	r.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	r.Recorded = s.recordedCosts(time.Now())
	if r.Recorded != nil && !r.ranOtherwise() {
		r.Recorded.Holders = nil // those of now say it, with how much is used
	}
	if r.carbon, r.carbonErr = s.carbonReport(nodes, time.Now()); r.carbon != nil {
		r.carbon.CheckedAt = r.CheckedAt
		if snap != nil {
			r.carbon.UsageWindow = snap.Window
		}
	}
	if snap != nil {
		r.UsageSource, r.UsageWindow = snap.Source, snap.Window
	} else if r.UsageLoading = s.usage.Running(); r.UsageLoading {
		r.Notes = append(r.Notes, "What pods really use is still being read. Until then it counts as not measured.")
	} else {
		r.Notes = append(r.Notes, noUsageNote(s.config))
	}
	if storageErr != nil {
		r.Notes = append(r.Notes, "Volumes are not counted, they could not be read: "+storageErr.Error())
	} else {
		for _, note := range storage.Notes {
			if note != growthNote { // changes no cost
				r.Notes = append(r.Notes, note)
			}
		}
		r.PricesLoading = storage.PricesLoading
		r.complete = !storage.PricesLoading && r.NodesPerMonth > 0 && balancerErr == nil && !networkLoading
	}
	if storageErr == nil && !r.PricesLoading && !r.UsageLoading && !trafficLoading && !hoursLoading && (snap != nil || s.config == nil || s.config.PrometheusURL == "") {
		c.last, c.at = r, time.Now()
		c.kept.set(c.last, c.at)
	}
	return r, nil
}

// noUsageNote says why use is missing: nothing to read it from, or no answer.
func noUsageNote(cfg *config.Config) string {
	if cfg != nil && cfg.PrometheusURL != "" {
		return "What pods really use is not known yet: Prometheus has not answered in time. Try again in a minute."
	}
	return "What pods really use is not known: it needs Prometheus (PROMETHEUS_URL) or metrics-server."
}

// costBook collects what each workload holds.
type costBook map[string]map[string]*WorkloadCost

func (b costBook) workload(namespace, name string) *WorkloadCost {
	if b[namespace] == nil {
		b[namespace] = map[string]*WorkloadCost{}
	}
	w := b[namespace][name]
	if w == nil {
		w = &WorkloadCost{Name: name}
		b[namespace][name] = w
	}
	return w
}

func buildCosts(nodes []TopologyNode, storage *StorageReport) *CostReport {
	guessed, guessedCost := 0, 0.0
	r := &CostReport{Nodes: len(nodes), Namespaces: []NamespaceCost{}, FreeRoom: []FreeRoom{}, Notes: []string{}}
	book := costBook{}
	pools := map[[2]string]*FreeRoom{} // by NodePool and node group
	gpu := &gpuCosts{}
	for i := range nodes {
		n := &nodes[i]
		workloads := make([]*WorkloadCost, len(n.Pods))
		for j, p := range n.Pods {
			name := p.WorkloadName
			if name == "" {
				name = p.Name
			}
			w := book.workload(p.Namespace, name)
			w.Pods++
			w.addPod(p)
			if w.Type == "" {
				w.Type = p.WorkloadType
			}
			workloads[j] = w
		}
		if n.CostPerHour == nil {
			r.UnpricedNodes++
			for _, w := range workloads {
				w.Unpriced++
			}
			continue
		}
		if estimatedPrice(n.CostSource) {
			r.EstimatedPriceNodes++
		}
		if priced(n) {
			r.addPrice(n.PricedAs, n.InstanceType, *n.CostPerHour, 1)
		}
		month := *n.CostPerHour * hoursPerMonth
		r.NodesPerMonth += month
		if n.CostSource == string(recommender.PricingSourceSpotEstimate) {
			guessed++
			guessedCost += month
		}
		if created, err := time.Parse(time.RFC3339, n.CreationTime); err == nil && time.Since(created) < 24*time.Hour {
			r.NewNodes++
			r.NewNodesPerMonth += month
			if n.GPUCapacity > 0 {
				r.newGPUPerMonth += month
			}
		}
		if n.GPUCapacity > 0 {
			gpu.add(n, month)
		}
		shares, ok := podShares(n)
		if !ok {
			r.UnsplitPerMonth += month
			for _, w := range workloads {
				w.Unpriced++
			}
			continue
		}
		free := 1.0
		for j, w := range workloads {
			sh := shares[j]
			free -= sh.held
			cost := CostSplit{CostPerMonth: month * sh.held}
			switch left := max(cost.CostPerMonth-month*sh.used, 0); { // rounding
			case !sh.measured:
				cost.UnmeasuredPerMonth = cost.CostPerMonth
			case n.GPUCapacity > 0:
				cost.UsedPerMonth, cost.GPUIdlePerMonth = month*sh.used, left
			default:
				cost.UsedPerMonth, cost.IdlePerMonth = month*sh.used, left
			}
			w.add(cost)
			w.NodesPerMonth += cost.CostPerMonth
			if w.heldIn == nil {
				w.heldIn = map[string]float64{}
			}
			w.heldIn[poolKey(n.NodePool, n.NodeGroup)] += cost.CostPerMonth
			if n.GPUCapacity > 0 {
				w.GPUNodesPerMonth += cost.CostPerMonth
			}
		}
		key := [2]string{n.NodePool, n.NodeGroup}
		pool := pools[key]
		if pool == nil {
			pool = &FreeRoom{NodePool: n.NodePool, NodeGroup: n.NodeGroup}
			pools[key] = pool
		}
		pool.Nodes++
		pool.PoolPerMonth += month
		pool.CostPerMonth += month * max(free, 0)
		r.FreePerMonth += month * max(free, 0)
	}
	r.GPU = gpu.sum()
	for _, p := range pools {
		r.FreeRoom = append(r.FreeRoom, *p)
	}
	sort.Slice(r.FreeRoom, func(i, j int) bool {
		a, b := r.FreeRoom[i], r.FreeRoom[j]
		if a.CostPerMonth != b.CostPerMonth {
			return a.CostPerMonth > b.CostPerMonth
		}
		if a.NodePool != b.NodePool {
			return a.NodePool < b.NodePool
		}
		return a.NodeGroup < b.NodeGroup
	})

	unused := map[string]*NamespaceCost{}
	if storage != nil {
		r.StoragePerMonth = storage.Summary.CostPerMonth
		r.UnpricedVolumes = storage.Summary.Unpriced
		for _, v := range storage.Volumes {
			if v.CostPerMonth == nil {
				if v.State == kubernetes.VolumeInUse {
					for _, name := range v.Workloads {
						w := book.workload(v.Namespace, name)
						w.addVolume(v, float64(len(v.Workloads)))
						w.Unpriced++
					}
				}
				continue
			}
			if v.State != kubernetes.VolumeInUse || len(v.Workloads) == 0 {
				ns := unused[v.Namespace]
				if ns == nil {
					ns = &NamespaceCost{}
					unused[v.Namespace] = ns
				}
				ns.UnusedVolumes++
				ns.UnusedVolumesPerMonth += *v.CostPerMonth
				r.UnusedVolumesPerMonth += *v.CostPerMonth
				continue
			}
			// Several workloads on one volume pay the same part each.
			part := CostSplit{CostPerMonth: *v.CostPerMonth / float64(len(v.Workloads))}
			if v.UsedPercent != nil {
				part.UsedPerMonth = part.CostPerMonth * *v.UsedPercent / 100
				part.IdlePerMonth = part.CostPerMonth - part.UsedPerMonth
			} else {
				part.UnmeasuredPerMonth = part.CostPerMonth
			}
			for _, name := range v.Workloads {
				w := book.workload(v.Namespace, name)
				w.addVolume(v, float64(len(v.Workloads)))
				w.add(part)
				w.StoragePerMonth += part.CostPerMonth
			}
		}
	}

	for namespace := range unused {
		if book[namespace] == nil {
			book[namespace] = map[string]*WorkloadCost{}
		}
	}
	for namespace, workloads := range book {
		ns := NamespaceCost{Name: namespace, Workloads: make([]WorkloadCost, 0, len(workloads))}
		if u := unused[namespace]; u != nil {
			ns.UnusedVolumes, ns.UnusedVolumesPerMonth = u.UnusedVolumes, u.UnusedVolumesPerMonth
		}
		for _, w := range workloads {
			ns.add(w.CostSplit)
			ns.Workloads = append(ns.Workloads, *w)
		}
		sort.Slice(ns.Workloads, func(i, j int) bool {
			a, b := ns.Workloads[i], ns.Workloads[j]
			if a.CostPerMonth != b.CostPerMonth {
				return a.CostPerMonth > b.CostPerMonth
			}
			return a.Name < b.Name
		})
		r.add(ns.CostSplit)
		r.Namespaces = append(r.Namespaces, ns)
	}
	sort.Slice(r.Namespaces, func(i, j int) bool {
		a, b := r.Namespaces[i], r.Namespaces[j]
		ca, cb := a.CostPerMonth+a.UnusedVolumesPerMonth, b.CostPerMonth+b.UnusedVolumesPerMonth
		if ca != cb {
			return ca > cb
		}
		return a.Name < b.Name
	})
	r.CostPerMonth = r.NodesPerMonth + r.StoragePerMonth
	r.SpotGuess = spotGuess(guessed, guessedCost, r.CostPerMonth)
	if r.UnpricedNodes > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s no known price and %s left out.", have(r.UnpricedNodes, "node"), isAre(r.UnpricedNodes)))
	}
	if r.UnsplitPerMonth > 0 {
		r.Notes = append(r.Notes, "Some nodes do not say how large they are, so their cost is in the total but not split.")
	}
	return r
}

// gpuCosts adds up the GPU nodes.
type gpuCosts struct {
	GPUCost
	measured, busy float64 // GPUs with a reading, and their percentages added up
}

func (g *gpuCosts) add(n *TopologyNode, month float64) {
	g.Nodes++
	g.GPUs += n.GPUCapacity
	g.CostPerMonth += month
	if n.GPUBusyPercent != nil {
		g.MeasuredNodes++
		g.measured += n.GPUCapacity
		g.busy += n.GPUCapacity * *n.GPUBusyPercent
	}
}

func (g *gpuCosts) sum() *GPUCost {
	if g.Nodes == 0 {
		return nil
	}
	if g.measured > 0 {
		busy := g.busy / g.measured
		g.BusyPercent = &busy
	}
	return &g.GPUCost
}

// podShare is the part of a node a pod holds and really uses, from 0 to 1.
type podShare struct {
	held, used float64
	measured   bool
}

// podShares splits a node among its pods. A pod holds what it requests, or
// what it uses when that is more, as a share of the CPU and of the memory that
// pods can have; half the price of the node goes by each. On a GPU node the
// price is that of the GPUs, so it goes to the pods that hold them, and they
// use it for the time the GPUs of the node worked: what each pod did with a
// GPU is not measured, so that is the same for all of them. Pods never
// hold more than the node together. ok is false for a node of unknown size.
func podShares(n *TopologyNode) (shares []podShare, ok bool) {
	shares = make([]podShare, len(n.Pods))
	total := 0.0
	if n.GPUCapacity > 0 {
		for i, p := range n.Pods {
			shares[i].held = gpuShare(n, p)
			// A pod without a GPU holds none of the price; nothing to measure.
			if n.GPUBusyPercent != nil {
				shares[i].measured = true
				shares[i].used = shares[i].held * min(max(*n.GPUBusyPercent/100, 0), 1)
			}
			total += shares[i].held
		}
	} else {
		if n.CPUUsage == nil || n.MemoryUsage == nil || n.CPUUsage.Allocatable <= 0 || n.MemoryUsage.Allocatable <= 0 {
			return nil, false
		}
		cpu, memory := n.CPUUsage.Allocatable, n.MemoryUsage.Allocatable
		for i, p := range n.Pods {
			s := &shares[i]
			held := [2]float64{p.Requests.CPUCores, p.Requests.MemoryGiB}
			if p.Usage != nil {
				s.measured = true
				s.used = (p.Usage.CPUCores/cpu + p.Usage.MemoryGiB/memory) / 2
				held = [2]float64{max(held[0], p.Usage.CPUCores), max(held[1], p.Usage.MemoryGiB)}
			}
			s.held = (held[0]/cpu + held[1]/memory) / 2
			total += s.held
		}
	}
	if total > 1 {
		for i := range shares {
			shares[i].held /= total
			shares[i].used /= total
		}
	}
	return shares, true
}

// attachPodCost sets what each pod holds of the price of its node. It needs the
// prices and the use of the pods, so it goes after both.
func attachPodCost(nodes []TopologyNode) {
	for i := range nodes {
		n := &nodes[i]
		if n.CostPerHour == nil {
			continue
		}
		shares, ok := podShares(n)
		if !ok {
			continue
		}
		for j, s := range shares {
			if n.GPUCapacity > 0 && s.held == 0 {
				continue
			}
			cost := *n.CostPerHour * hoursPerMonth * s.held
			n.Pods[j].CostPerMonth = &cost
		}
	}
}

func gpuShare(n *TopologyNode, p TopologyPod) float64 {
	if n.GPUMemTotalMiB > 0 && p.Requests.GPUMemMiB > 0 {
		return p.Requests.GPUMemMiB / n.GPUMemTotalMiB
	}
	return p.Requests.GPU / n.GPUCapacity
}

func estimatedPrice(source string) bool {
	switch recommender.PricingSource(source) {
	case recommender.PricingSourceAWSPricingAPI, recommender.PricingSourceScaleway, recommender.PricingSourceSpotMarket:
		return false
	}
	return true
}

func have(n int, word string) string {
	if n == 1 {
		return "1 " + word + " has"
	}
	return count(n, word) + " have"
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
