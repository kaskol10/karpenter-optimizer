package api

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/alerts"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/litellm"
	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/spotmarket"
	"github.com/karpenter-optimizer/internal/usage"
)

// Severities of an AttentionItem, the most urgent first.
const (
	severityCritical = "critical" // something is down
	severityWarning  = "warning"  // something is stuck or at risk
	severitySaving   = "saving"   // nothing is wrong, but it costs more than it has to
	severityInfo     = "info"     // nothing is wrong and nothing to do, but good to know
)

// Whether an item states what was observed or what was worked out.
const (
	basisMeasured  = "measured"
	basisEstimated = "estimated"
)

const (
	attentionCacheTTL = 15 * time.Second
	attentionTimeout  = 45 * time.Second
	// pendingGrace leaves out pods that wait for a node Karpenter is starting.
	pendingGrace = 5 * time.Minute
	// idleGPUGrace leaves out GPU nodes that are still loading a model or have
	// just lost one.
	idleGPUGrace = 30 * time.Minute
	// quietGPUPct is how little of a day the GPUs of a node work to be listed,
	// and quietGPUAge how old the node is: the reading is of 24 hours.
	quietGPUPct = 5.0
	quietGPUAge = 24 * time.Hour
	// kvPressurePct and gatewayErrorPct match the Serving page and the alert
	// defaults.
	kvPressurePct   = 85.0
	gatewayErrorPct = 5.0
	// gatewayMinFailed requests must fail before a rate means anything.
	gatewayMinFailed = 5
	// riskyBand is the interruption band from which Spot nodes are listed:
	// 15-20% or more.
	riskyBand = 3
	// maxNames is how many names an item spells out.
	maxNames      = 5
	hoursPerMonth = 730
)

// AttentionItem is one thing worth looking at: what is wrong, how we know, and
// where to act on it.
type AttentionItem struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Severity string   `json:"severity"`
	Title    string   `json:"title"`
	Evidence []string `json:"evidence,omitempty"`
	Basis    string   `json:"basis"`           // measured or estimated
	Since    string   `json:"since,omitempty"` // RFC3339
	// CostPerHour is what it costs while it lasts, or what the saving is worth.
	CostPerHour float64 `json:"costPerHour,omitempty"`
	Action      string  `json:"action"` // label of the link
	Path        string  `json:"path"`   // the page of this app to open
	// worth is what a month may cost when that is not certain: it only ranks.
	worth float64
}

// AttentionCheck is one thing that was looked at. An empty list only means
// "all fine" for the checks that ran.
type AttentionCheck struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`             // it could be checked
	Note string `json:"note,omitempty"` // why not, or what is still running
}

// AttentionReport is the ranked list and what it is based on.
type AttentionReport struct {
	Items     []AttentionItem  `json:"items"`
	Checks    []AttentionCheck `json:"checks"`
	CheckedAt string           `json:"checkedAt"`
	// Refreshing: as in CostReport.
	Refreshing bool `json:"refreshing,omitempty"`
}

// attentionInput is everything the list is built from.
type attentionInput struct {
	now         time.Time
	currency    string // symbol
	nodes       []kubernetes.NodeInfo
	deadPods    map[string][]kubernetes.PodInfo // by node, only nodes that are down
	pending     []kubernetes.PendingPod
	restarts    []kubernetes.ContainerRestart
	notReady    []kubernetes.NotReadyPod
	disruptions []kubernetes.NodeDisruptionInfo
	serving     []llmhealth.PodHealth
	gateway     *litellm.GatewayHealth
	firing      []alerts.FiringAlert
	savings     []recommender.NodePoolCapacityRecommendation
	price       nodePrice
	spot        *spotmarket.Market
	storage     *StorageReport
	gpuBusy     map[string]float64              // by node, percentage of the last 24 hours
	quietPods   map[string][]kubernetes.PodInfo // by node, only nodes that are nearly empty
	podUse      map[string]usage.PodUsage       // by namespace/name
	gpuHours    []usage.GPUHour                 // of the last days
	gpuPerHour  float64                         // what a GPU costs, 0 while not known
	priceRises  []priceRise
	costRises   *costRises
	network     *NetworkCost // nil while not known
}

type attentionCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	last *AttentionReport
	kept kept[AttentionReport]
}

// GetAttention godoc
// @Summary      What needs attention
// @Description  Ranked list of what is down, stuck, at risk or costs more than it has to, each with its evidence and the page to act on it, plus which checks ran.
// @Tags         cluster
// @Produce      json
// @Success      200  {object}  AttentionReport
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /attention [get]
func (s *Server) getAttention(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if old := s.attention.kept.old(time.Now(), attentionCacheTTL, func() { s.attentionReport(context.Background()) }); old != nil {
		r := *old
		r.Refreshing = true
		c.JSON(200, &r)
		return
	}
	c.JSON(200, s.attentionReport(c.Request.Context()))
}

// attentionReport runs every check, at most once per attentionCacheTTL. A
// check that fails is reported as such and does not stop the others.
func (s *Server) attentionReport(ctx context.Context) *AttentionReport {
	c := &s.attention
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.at) < attentionCacheTTL {
		return c.last
	}
	// The result is shared, so one caller going away must not cut it short.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attentionTimeout)
	defer cancel()

	in, checks := s.gatherAttention(ctx)
	report := &AttentionReport{Items: buildAttention(in), Checks: checks, CheckedAt: in.now.UTC().Format(time.RFC3339)}
	c.last, c.at = report, time.Now()
	c.kept.set(c.last, c.at)
	return report
}

func (s *Server) gatherAttention(ctx context.Context) (attentionInput, []AttentionCheck) {
	in := attentionInput{
		now:      time.Now(),
		currency: recommender.CurrencySymbol(s.config),
		price:    s.instancePricer(ctx),
		spot:     s.spotMarket,
	}
	var checks []AttentionCheck
	check := func(name string, err error) {
		ch := AttentionCheck{Name: name, OK: err == nil}
		if err != nil {
			ch.Note = err.Error()
		}
		checks = append(checks, ch)
	}

	// Each one only waits for the cluster, so they run side by side.
	var nodesErr, pendingErr, restartsErr, disruptionsErr, storageErr, servingErr, gatewayErr, networkErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		if in.nodes, nodesErr = s.k8sClient.GetAllNodesWithUsage(ctx); nodesErr == nil {
			in.deadPods, in.quietPods, nodesErr = s.podsToExplain(ctx, in.nodes, in.now)
		}
	})
	wg.Go(func() { in.pending, pendingErr = s.k8sClient.ListPendingPods(ctx) })
	wg.Go(func() { in.restarts, in.notReady, restartsErr = s.k8sClient.ListRestarts(ctx) })
	wg.Go(func() { in.disruptions, disruptionsErr = s.k8sClient.GetNodeDisruptions(ctx) })
	wg.Go(func() { in.storage, storageErr = s.storageReport(ctx) })
	wg.Go(func() { in.serving, servingErr = s.servingHealth(ctx) })
	wg.Go(func() { in.gateway, gatewayErr = s.gatewayHealth(ctx) })
	wg.Go(func() {
		// The list must not wait for a slow Prometheus: the reading goes on
		// in the background and is there the next time.
		usageCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if snap := s.usage.Get(usageCtx); snap != nil {
			in.gpuBusy, in.podUse = snap.GPUBusy, snap.Pods
		}
	})
	if s.network != nil {
		wg.Go(func() { in.network, networkErr = s.recentNetwork(ctx) })
	}
	wg.Wait()
	in.gpuHours, in.gpuPerHour, _, _ = s.gpuHistory.get(in.now)
	in.priceRises = s.readPriceRises(in.now, in.price)
	in.costRises = s.readCostRises(in.now)

	check("Nodes", nodesErr)
	check("Pods waiting to start", pendingErr)
	check("Restarts", restartsErr)
	check("Node disruptions", disruptionsErr)
	check("Volumes", storageErr)
	if in.costRises != nil {
		check("Cost against the week before", nil)
	}
	if s.network != nil {
		check("Network traffic", networkErr)
	}
	if servingErr != nil || len(in.serving) > 0 {
		check("Model servers", servingErr)
	}
	if len(in.gpuBusy) > 0 {
		check("GPU use", nil)
	}
	if g := in.gateway; gatewayErr != nil || g != nil {
		switch {
		case gatewayErr != nil:
		case g.AuthError != "":
			gatewayErr = errors.New(g.AuthError)
		case g.MetricsOff != "":
			gatewayErr = errors.New(g.MetricsOff)
		}
		check("LLM gateway", gatewayErr)
	}
	if s.alertsManager != nil {
		if enabled, firing := s.alertsManager.Status(); enabled {
			in.firing = firing
			check("Alerts", nil)
		}
	}
	if !s.spotMarket.BandsAsOf().IsZero() {
		check("Spot interruption rates", nil)
	}
	if s.hasKarpenter() {
		res, running := s.savingsNow()
		in.savings = res.recs
		switch {
		case res.tooEarly():
			check("NodePool sizes", errors.New("still being worked out"))
		case !res.asOf.IsZero():
			check("NodePool sizes", nil)
		case running:
			check("NodePool sizes", errors.New("still being worked out"))
		default:
			check("NodePool sizes", res.err)
		}
	}
	return in, checks
}

// podsToExplain are the pods on nodes that are down, and on nodes that are
// nearly empty, by node.
func (s *Server) podsToExplain(ctx context.Context, nodes []kubernetes.NodeInfo, now time.Time) (dead, quiet map[string][]kubernetes.PodInfo, err error) {
	isQuiet := nearlyEmptyNodes(nodes, now)
	wanted := map[string]bool{}
	for name := range isQuiet {
		wanted[name] = true
	}
	for _, n := range notReadyNodes(nodes, now) {
		wanted[n.Name] = true
	}
	pods, err := s.k8sClient.GetPodsOnNodes(ctx, wanted)
	if err != nil {
		return nil, nil, err
	}
	dead, quiet = map[string][]kubernetes.PodInfo{}, map[string][]kubernetes.PodInfo{}
	for _, p := range pods {
		if isQuiet[p.NodeName] {
			quiet[p.NodeName] = append(quiet[p.NodeName], p)
		} else {
			dead[p.NodeName] = append(dead[p.NodeName], p)
		}
	}
	return dead, quiet, nil
}

// buildAttention turns what was gathered into the ranked list.
func buildAttention(in attentionInput) []AttentionItem {
	items := []AttentionItem{}
	dead := map[string]bool{}
	for _, n := range notReadyNodes(in.nodes, in.now) {
		dead[n.Name] = true
		items = append(items, deadNodeItem(in, n))
	}
	items = append(items, pendingItems(in)...)
	items = append(items, restartItems(in)...)
	items = append(items, blockedItems(in, dead)...)
	items = append(items, servingItems(in)...)
	items = append(items, gatewayItems(in)...)
	items = append(items, alertItems(in, items)...)
	items = append(items, spotRiskItems(in)...)
	if day := append(idleGPUItems(in, dead), quietGPUItems(in, dead)...); len(day) > 0 {
		items = append(items, day...)
	} else {
		items = append(items, quietGPUWeekItems(in)...)
	}
	items = append(items, nearlyEmptyItems(in)...)
	items = append(items, storageItems(in)...)
	items = append(items, savingItems(in)...)
	items = append(items, downloadItems(in)...)
	items = append(items, costRiseItems(in)...)
	items = append(items, priceRiseItems(in)...)

	rank := map[string]int{severityCritical: 0, severityWarning: 1, severitySaving: 2, severityInfo: 3}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Severity != b.Severity {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.Severity == severitySaving && max(a.CostPerHour*hoursPerMonth, a.worth) > max(b.CostPerHour*hoursPerMonth, b.worth)
	})
	return items
}

func deadNodeItem(in attentionInput, n NotReadyNode) AttentionItem {
	item := AttentionItem{
		ID: "node-down/" + n.Name, Kind: "node-down", Severity: severityCritical, Basis: basisMeasured, Since: n.Since,
		Title:  fmt.Sprintf("Node %s is not ready", shortNode(n.Name)),
		Action: "See what is on it",
		Path:   pathTo("/cluster/topology", "node", n.Name),
	}
	if n.Reason == "NodeStatusUnknown" {
		item.Evidence = append(item.Evidence, "It stopped reporting to Kubernetes.")
	} else if n.Reason != "" {
		item.Evidence = append(item.Evidence, "Reported reason: "+n.Reason+".")
	}
	workloads := workloadsOn(in.deadPods[n.Name])
	stuck := map[string]bool{}
	for _, p := range in.pending {
		if name := p.Namespace + "/" + p.WorkloadName; workloads[name] != "" && in.now.Sub(p.Since) >= pendingGrace {
			stuck[name] = true
		}
	}
	if len(stuck) > 0 {
		item.Evidence = append(item.Evidence, "Still waiting to start on another node: "+names(sortedKeysOf(stuck))+".")
	}
	// A StatefulSet does not replace a pod until the old one is gone.
	held := map[string]bool{}
	for name, kind := range workloads {
		if kind == "statefulset" {
			held[name] = true
		}
	}
	if len(held) > 0 {
		item.Evidence = append(item.Evidence, "StatefulSet pods held on it, not replaced until the node is removed or comes back: "+names(sortedKeysOf(held))+".")
	}
	if rest := len(workloads) - len(held); rest > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("It also ran pods of %s.", count(rest, "other workload")))
	}
	return item
}

// workloadsOn is the workloads with live pods on a node, by name, with their
// type. DaemonSets are left out: they belong to the node.
func workloadsOn(pods []kubernetes.PodInfo) map[string]string {
	out := map[string]string{}
	for _, p := range pods {
		if p.WorkloadType != "daemonset" && p.Phase != "Succeeded" && p.Phase != "Failed" {
			out[p.Namespace+"/"+p.WorkloadName] = p.WorkloadType
		}
	}
	return out
}

// pendingItems groups waiting pods by cause: no node takes them, or the node
// they are on cannot start them. Pods that wait because their old node is down
// are left to that node's item.
func pendingItems(in attentionInput) []AttentionItem {
	explained := map[string]bool{}
	for _, pods := range in.deadPods {
		for name := range workloadsOn(pods) {
			explained[name] = true
		}
	}
	arch := map[string]string{}
	for _, n := range in.nodes {
		arch[n.Name] = n.Architecture
	}
	schedule := gpuNodeSchedule(in)
	groups := map[string][]kubernetes.PendingPod{}
	for _, p := range in.pending {
		if in.now.Sub(p.Since) < pendingGrace || explained[p.Namespace+"/"+p.WorkloadName] {
			continue
		}
		key := p.Reason
		switch {
		case schedule != nil && waitsForGPU(p):
			key = "NoGPUNode"
		case p.NodeName == "":
			key = "Unschedulable"
		case key == "ErrImagePull": // the same pod says one, then the other
			key = "ImagePullBackOff"
		}
		groups[key] = append(groups[key], p)
	}
	var items []AttentionItem
	for _, reason := range sortedKeysOf(groups) {
		pods := groups[reason]
		sort.Slice(pods, func(i, j int) bool { return pods[i].Since.Before(pods[j].Since) })
		first := pods[0]
		item := AttentionItem{
			ID: "pods-pending/" + reason, Kind: "pods-pending", Severity: severityWarning, Basis: basisMeasured,
			Since:    first.Since.UTC().Format(time.RFC3339),
			Title:    fmt.Sprintf("%s cannot start: %s", count(len(pods), "pod"), reason),
			Evidence: pendingEvidence(pods, arch),
			Action:   "See the pod",
			Path:     "/cluster/topology?" + url.Values{"node": {first.NodeName}, "pod": {first.Namespace + "/" + first.Name}}.Encode(),
		}
		if first.NodeName == "" {
			item.Title = fmt.Sprintf("No node takes %s", count(len(pods), "pod"))
			item.Action, item.Path = "Open the topology", "/cluster/topology"
			list := make([]string, len(pods))
			for i, p := range pods {
				list[i] = p.Namespace + "/" + p.Name
			}
			item.Evidence = []string{names(list) + "."}
			if first.Message != "" {
				item.Evidence = append(item.Evidence, "Scheduler: "+first.Message)
			}
			if reason == "NoGPUNode" {
				item.Evidence = item.Evidence[:1] // the scheduler only says that no node fits
				gpuWaitItem(&item, len(pods), schedule)
			}
		}
		items = append(items, item)
	}
	return items
}

func blockedItems(in attentionInput, dead map[string]bool) []AttentionItem {
	var items []AttentionItem
	for _, d := range in.disruptions {
		// A node that is down is listed already, with the reason that matters.
		if !d.IsBlocked || !d.NodeStillExists || dead[d.NodeName] {
			continue
		}
		item := AttentionItem{
			ID: "drain-blocked/" + d.NodeName, Kind: "drain-blocked", Severity: severityWarning, Basis: basisMeasured, Since: d.FirstSeen,
			Title:  fmt.Sprintf("Karpenter cannot remove node %s", shortNode(d.NodeName)),
			Action: "See what blocks it",
			Path:   "/cluster/disruptions",
		}
		// Kubernetes forgets events after an hour or so: the node knows better
		// since when it is being removed.
		if d.DeletionTime != "" {
			item.Since = d.DeletionTime
		}
		var pdbs []string
		for _, p := range d.BlockingPDBDetails {
			pdbs = append(pdbs, p.PDBName)
		}
		if len(pdbs) > 0 {
			item.Evidence = append(item.Evidence, "Disruption budgets that allow no eviction: "+names(pdbs)+".")
		} else if d.BlockingReason != "" {
			item.Evidence = append(item.Evidence, sentence(d.BlockingReason))
		}
		if in.price != nil && d.InstanceType != "" {
			if cost, _, ok := in.price(d.InstanceType, pricedCapacityType(d.CapacityType)); ok {
				item.CostPerHour = cost
				item.Evidence = append(item.Evidence, fmt.Sprintf("It costs %s%.2f an hour while it stays.", in.currency, cost))
			}
		}
		items = append(items, item)
	}
	return items
}

// outOfReach says that the servers run and this app cannot get to them: none
// of them answers it, and Kubernetes finds each one ready. Those that are still
// starting tell nothing.
func outOfReach(pods []llmhealth.PodHealth) bool {
	ready := 0
	for _, p := range pods {
		switch {
		case p.Online:
			return false
		case p.KubernetesReady:
			ready++
		case p.StartingSince == "":
			return false
		}
	}
	return ready > 0
}

const outOfReachHow = "A network policy can keep this app away from them, and so can running it outside the cluster. Load, speed and errors are not known until then."

func servingItems(in attentionInput) []AttentionItem {
	var items []AttentionItem
	var starting, away []string
	since := ""
	unreachable := outOfReach(in.serving)
	for _, p := range in.serving {
		if p.Online {
			continue
		}
		if name := p.Namespace + "/" + p.Name; p.StartingSince != "" {
			starting = append(starting, name)
			if since == "" || p.StartingSince < since {
				since = p.StartingSince
			}
		} else if unreachable {
			away = append(away, name)
		}
	}
	if len(away) > 0 {
		title := "This app cannot reach the model server, which is ready"
		if len(away) > 1 {
			title = fmt.Sprintf("This app cannot reach any of the %d model servers that are ready", len(away))
		}
		items = append(items, AttentionItem{
			ID: "serving-unreachable", Kind: "serving-unreachable", Severity: severityWarning, Basis: basisMeasured, Title: title,
			Evidence: []string{names(away) + ".", "Their readiness probes pass, so they answer Kubernetes.", outOfReachHow},
			Action:   "Open the servers", Path: "/inference/serving",
		})
	}
	if len(starting) > 0 {
		title := "1 model server is still starting"
		if len(starting) > 1 {
			title = fmt.Sprintf("%d model servers are still starting", len(starting))
		}
		items = append(items, AttentionItem{
			ID: "serving-starting", Kind: "serving-starting", Severity: severityWarning, Basis: basisMeasured, Since: since, Title: title,
			Evidence: []string{names(starting) + ".", "They answer nobody until their model is loaded, which can take many minutes."},
			Action:   "Open the servers", Path: "/inference/serving",
		})
	}
	for _, p := range in.serving {
		if !p.Online && (p.StartingSince != "" || unreachable) {
			continue
		}
		name := p.Namespace + "/" + p.Name
		item := AttentionItem{Basis: basisMeasured, Action: "Open the server", Path: pathTo("/inference/serving", "pod", name)}
		label := name
		if p.Model != "" {
			label = p.Model + " (" + name + ")"
		}
		if !p.Online {
			item.ID, item.Kind, item.Severity = "serving-offline/"+name, "serving-offline", severityCritical
			item.Title = "Model server " + label + " does not answer this app"
			if p.Error != "" {
				item.Evidence = []string{sentence(p.Error)}
			}
			items = append(items, item)
			continue
		}
		if p.PreemptionsRecent != nil && *p.PreemptionsRecent > 0 {
			item.Evidence = append(item.Evidence, fmt.Sprintf("%s in the last 5 minutes: requests ran again because the KV cache was full.", count(int(*p.PreemptionsRecent), "preemption")))
		}
		if p.KVCachePercent != nil && *p.KVCachePercent >= kvPressurePct {
			item.Evidence = append(item.Evidence, fmt.Sprintf("KV cache is %.0f%% full.", *p.KVCachePercent))
		}
		if len(item.Evidence) == 0 {
			continue // a queue alone is normal under load
		}
		if p.Waiting > 0 {
			item.Evidence = append(item.Evidence, fmt.Sprintf("%s waiting.", count(p.Waiting, "request")))
		}
		item.ID, item.Kind, item.Severity = "serving-pressure/"+name, "serving-pressure", severityWarning
		item.Title = "Model server " + label + " is short of GPU memory"
		items = append(items, item)
	}
	return items
}

func gatewayItems(in attentionInput) []AttentionItem {
	g := in.gateway
	if g == nil || g.AuthError != "" || g.MetricsOff != "" {
		return nil // no gateway, or no metrics to read: nothing is known
	}
	item := AttentionItem{ID: "gateway", Kind: "gateway", Severity: severityCritical, Basis: basisMeasured, Action: "Open the gateway", Path: "/inference/gateway"}
	switch {
	case !g.Online:
		item.Title = "The LLM gateway does not answer this app"
		if g.Error != "" {
			item.Evidence = []string{sentence(g.Error)}
		}
		if g.KubernetesReady {
			item.Severity = severityWarning
			item.Title = "This app cannot reach the LLM gateway, which is ready"
			item.Evidence = []string{"The readiness probe of each replica passes, so they answer Kubernetes.", outOfReachHow}
		}
	case gatewayFailing(g):
		r := *g.Recent
		when := recentText(r.Minutes)
		item.Severity = severityWarning
		item.Title = fmt.Sprintf("%.1f%% of the gateway's requests failed", *r.ErrorRatePct)
		item.Evidence = []string{fmt.Sprintf("%d of %d in the last %s.", r.FailedRequests, r.TotalRequests, when)}
		failing := failingModels(g.Recent)
		if len(failing) == 0 {
			break
		}
		if worst := failing[0]; worst.FailedRequests*2 >= r.FailedRequests {
			item.Title = fmt.Sprintf("%.1f%% of the requests to %s failed", *worst.ErrorRatePct, worst.Model)
			item.Evidence = []string{fmt.Sprintf("%d of %d in the last %s.", worst.FailedRequests, worst.TotalRequests, when)}
			failing = failing[1:]
			r = withoutModel(r, worst)
		}
		for _, m := range failing[:min(len(failing), maxNames)] {
			item.Evidence = append(item.Evidence, fmt.Sprintf("%s: %d of %d failed.", m.Model, m.FailedRequests, m.TotalRequests))
			r = withoutModel(r, m)
		}
		if r.TotalRequests > 0 {
			item.Evidence = append(item.Evidence, fmt.Sprintf("Everything else: %d of %d failed.", r.FailedRequests, r.TotalRequests))
		}
	default:
		return nil
	}
	if n := gpuWaiters(in); n > 0 && g.Online {
		item.Evidence = append(item.Evidence, fmt.Sprintf("There is no GPU node now and %s for one: a model they serve cannot answer until it is there.", waitText(n)))
	}
	return []AttentionItem{item}
}

// gatewayFailing is true when more than gatewayErrorPct of the recent requests
// failed, and not just one or two of a quiet hour.
func gatewayFailing(g *litellm.GatewayHealth) bool {
	r := g.Recent
	return r != nil && r.ErrorRatePct != nil && *r.ErrorRatePct > gatewayErrorPct && r.FailedRequests >= gatewayMinFailed
}

func recentText(minutes int) string {
	if minutes >= 60 {
		return "hour"
	}
	return fmt.Sprintf("%d minutes", minutes)
}

// failingModels are the models that fail more often than gatewayErrorPct, the
// one with most failures first.
func failingModels(r *litellm.RecentTraffic) []litellm.RecentModel {
	var out []litellm.RecentModel
	for _, m := range r.Models {
		if m.ErrorRatePct != nil && *m.ErrorRatePct > gatewayErrorPct {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FailedRequests > out[j].FailedRequests })
	return out
}

// withoutModel is the requests that are left without those of m.
func withoutModel(r litellm.RecentTraffic, m litellm.RecentModel) litellm.RecentTraffic {
	return litellm.RecentTraffic{
		TotalRequests:  max(r.TotalRequests-m.TotalRequests, 0),
		FailedRequests: max(r.FailedRequests-m.FailedRequests, 0),
	}
}

// alertKinds are the items that already say what an alert says, with detail.
var alertKinds = map[string][]string{
	alerts.CondDisruptionBlocked: {"drain-blocked", "node-down"},
	alerts.CondServingPressure:   {"serving-pressure"},
	alerts.CondServingOffline:    {"serving-offline", "serving-unreachable", "serving-starting"},
	alerts.CondGateway:           {"gateway"},
}

// alertItems adds the firing alerts no other item covers.
func alertItems(in attentionInput, items []AttentionItem) []AttentionItem {
	have := map[string]bool{}
	for _, item := range items {
		have[item.Kind] = true
	}
	var out []AttentionItem
next:
	for _, a := range in.firing {
		for _, kind := range alertKinds[a.ID] {
			if have[kind] {
				continue next
			}
		}
		severity := severityWarning
		if a.Severity == alerts.SeverityCritical {
			severity = severityCritical
		}
		path, action := "/", "Open the overview"
		switch a.ID {
		case alerts.CondDisruptionBlocked:
			path, action = "/cluster/disruptions", "Open disruptions"
		case alerts.CondServingPressure, alerts.CondServingOffline:
			path, action = "/inference/serving", "Open serving"
		case alerts.CondGateway:
			path, action = "/inference/gateway", "Open the gateway"
		case alerts.CondCostSpike:
			path, action = pathTo("/cluster/topology", "lens", "cost"), "See cost by node"
		}
		out = append(out, AttentionItem{
			ID: "alert/" + a.ID, Kind: "alert", Severity: severity, Title: a.Title, Basis: basisMeasured,
			Since: a.Since.UTC().Format(time.RFC3339), Evidence: []string{"This alert is firing."}, Action: action, Path: path,
		})
	}
	return out
}

func spotRiskItems(in attentionInput) []AttentionItem {
	nodes := map[string]int{}
	total := 0
	for _, n := range in.nodes {
		if n.CapacityType != "spot" || n.LeavingSince != "" {
			continue
		}
		if r := interruptionOf(in.spot, n.InstanceType); r != nil && r.Band >= riskyBand {
			nodes[fmt.Sprintf("%s (%s)", n.InstanceType, r.Label)]++
			total++
		}
	}
	if total == 0 {
		return nil
	}
	return []AttentionItem{{
		ID: "spot-risk", Kind: "spot-risk", Severity: severityWarning, Basis: basisMeasured,
		Title: fmt.Sprintf("%s on types AWS often takes back", count(total, "Spot node")),
		Evidence: []string{
			"Share taken back last month, region-wide: " + names(sortedKeysOf(nodes)) + ".",
			"It says how risky the type is, not that these nodes are about to go.",
		},
		Action: "See them in the topology", Path: pathTo("/cluster/topology", "lens", "interruption"),
	}}
}

func idleGPUItems(in attentionInput, dead map[string]bool) []AttentionItem {
	var items []AttentionItem
	for _, n := range in.nodes {
		if n.GPUCapacity <= 0 || n.GPUAllocated > 0 || n.GPUPods > 0 || n.PodsUnknown || n.LeavingSince != "" || dead[n.Name] {
			continue
		}
		created, err := time.Parse(time.RFC3339, n.CreationTime)
		if err != nil || in.now.Sub(created) < idleGPUGrace {
			continue
		}
		item := AttentionItem{
			ID: "gpu-idle/" + n.Name, Kind: "gpu-idle", Severity: severitySaving, Basis: basisMeasured,
			Title:    fmt.Sprintf("No pod uses the GPUs of node %s", shortNode(n.Name)),
			Evidence: []string{fmt.Sprintf("%s, none requested by a pod.", count(int(n.GPUCapacity), "GPU"))},
			Action:   "See the node", Path: pathTo("/cluster/topology", "node", n.Name),
		}
		if in.price != nil && n.InstanceType != "" {
			if cost, _, ok := in.price(n.InstanceType, pricedCapacityType(n.CapacityType)); ok {
				item.CostPerHour = cost
				item.Evidence = append(item.Evidence, fmt.Sprintf("The node costs %s%.2f an hour.", in.currency, cost))
			}
		}
		items = append(items, item)
	}
	return items
}

// quietGPUItems is one item for the nodes whose GPUs are held by pods and
// hardly worked for a whole day, the most expensive node first.
func quietGPUItems(in attentionInput, dead map[string]bool) []AttentionItem {
	type quiet struct {
		node kubernetes.NodeInfo
		busy float64
		cost float64
	}
	var list []quiet
	pods, cost, priced := 0, 0.0, true
	for _, n := range in.nodes {
		busy, measured := in.gpuBusy[n.Name]
		if !measured || busy >= quietGPUPct || n.GPUCapacity <= 0 || n.PodsUnknown || n.LeavingSince != "" || dead[n.Name] {
			continue
		}
		if n.GPUPods <= 0 {
			continue // idleGPUItems has it
		}
		if created, err := time.Parse(time.RFC3339, n.CreationTime); err != nil || in.now.Sub(created) < quietGPUAge {
			continue
		}
		q := quiet{node: n, busy: busy}
		known := false
		if in.price != nil && n.InstanceType != "" {
			q.cost, _, known = in.price(n.InstanceType, pricedCapacityType(n.CapacityType))
		}
		priced = priced && known
		cost += q.cost
		pods += n.GPUPods
		list = append(list, q)
	}
	if len(list) == 0 {
		return nil
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].cost > list[j].cost })
	item := AttentionItem{
		ID: "gpu-quiet", Kind: "gpu-quiet", Severity: severitySaving, Basis: basisMeasured,
		Title:  fmt.Sprintf("The GPUs of node %s worked %s of the last 24 hours", shortNode(list[0].node.Name), busyText(list[0].busy)),
		Action: "See who holds them", Path: pathTo("/cluster/costs", "sort", "idle"),
	}
	costs := "The node costs %s%.2f an hour, about %s%s if it runs all month."
	if len(list) > 1 {
		costs = "The nodes cost %s%.2f an hour, about %s%s if they run all month."
		item.Title = fmt.Sprintf("The GPUs of %d nodes hardly worked in the last 24 hours", len(list))
		var each []string
		for _, q := range list {
			each = append(each, fmt.Sprintf("%s (%s)", shortNode(q.node.Name), busyText(q.busy)))
		}
		item.Evidence = append(item.Evidence, "How much of the time they worked: "+names(each)+".")
	}
	if priced {
		item.CostPerHour = cost
		item.Evidence = append(item.Evidence, fmt.Sprintf(costs, in.currency, cost, in.currency, whole(cost*hoursPerMonth)))
	}
	item.Evidence = append(item.Evidence, fmt.Sprintf("Held by %s. A loaded model holds its GPU also when nobody asks it anything.", count(pods, "pod")))
	item.Evidence = append(item.Evidence, "One day says little if it was a quiet one. If normal days look the same, share the GPUs between more models, use fewer, or stop them when nobody works.")
	return []AttentionItem{item}
}

// quietGPUWeekItems says it for GPUs whose nodes are never a day old, because
// they only run in working hours: from the hours of the last days.
func quietGPUWeekItems(in attentionInput) []AttentionItem {
	quiet := quietHours(in.gpuHours, in.gpuPerHour)
	x := quietWeekSaving(in.gpuHours, in.gpuPerHour)
	var evidence []string
	switch {
	case x != nil:
		if len(quiet) > 0 {
			q := quietHoursSaving(quiet)
			evidence = append(evidence, fmt.Sprintf("%s, which is up to %s%s of it.", q.Title, in.currency, whole(q.PerMonth)))
		}
	case len(quiet) > 0:
		q := quietHoursSaving(quiet)
		x, evidence = &q, []string{q.Mind[0]}
	default:
		return nil
	}
	if x.PerMonth < minSaving {
		return nil
	}
	evidence = append([]string{fmt.Sprintf("They cost about %s%s a month at the hours they ran in the last %d days.", in.currency, whole(x.PerMonth), usage.GPUHourDays)}, evidence...)
	return []AttentionItem{{
		ID: "gpu-quiet-week", Kind: "gpu-quiet-week", Severity: severitySaving, Basis: basisMeasured, Title: x.Title,
		Evidence:    append(evidence, "A week of holidays looks the same. "+x.How),
		CostPerHour: x.PerMonth / hoursPerMonth, Action: x.Action, Path: x.Path,
	}}
}

// busyText is a small share of the time, without a false zero.
func busyText(percentage float64) string {
	if percentage < 1 {
		return "less than 1%"
	}
	return fmt.Sprintf("%.0f%%", percentage)
}

func savingItems(in attentionInput) []AttentionItem {
	var items []AttentionItem
	for _, r := range in.savings {
		if !r.HasRecommendation || len(r.RecommendedInstanceTypes) == 0 || r.Average != nil && savesPerMonth(r) < minSaving {
			continue
		}
		evidence := []string{
			fmt.Sprintf("Its pods request %s of the CPU and %s of the memory.", percent(r.CurrentCPUUsed, r.CurrentCPUCapacity), percent(r.CurrentMemoryUsed, r.CurrentMemoryCapacity)),
			fmt.Sprintf("%d × %s would hold them, instead of %s.", r.RecommendedNodes, r.RecommendedInstanceTypes[0], strings.Join(r.CurrentInstanceTypes, ", ")),
		}
		if note := averageNote(r); note != "" {
			evidence = append(evidence, note)
		}
		if r.Risk != "" {
			evidence = append(evidence, "Risk: "+r.Risk+".")
		}
		items = append(items, AttentionItem{
			ID: "saving/" + r.NodePoolName, Kind: "saving", Severity: severitySaving, Basis: basisEstimated,
			Title:    fmt.Sprintf("NodePool %s could cost %s%s less a month (%.0f%%)", r.NodePoolName, in.currency, whole(savesPerMonth(r)), savesPercent(r)),
			Evidence: evidence, CostPerHour: savesPerMonth(r) / hoursPerMonth,
			Action: "See the smaller setup", Path: pathTo("/optimize/recommendations", "pool", r.NodePoolName),
		})
	}
	return items
}

func pathTo(path, key, value string) string {
	if value == "" {
		return path
	}
	return path + "?" + url.Values{key: {value}}.Encode()
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// names joins a list, spelling out the first few.
func names(list []string) string {
	if len(list) <= maxNames {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:maxNames], ", "), len(list)-maxNames)
}

func percent(part, whole float64) string {
	if whole <= 0 {
		return "an unknown share"
	}
	return fmt.Sprintf("%.0f%%", part/whole*100)
}

func sentence(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), ".")
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// shortNode drops the domain AWS gives every node of a region.
func shortNode(name string) string {
	if host, domain, ok := strings.Cut(name, "."); ok && strings.HasSuffix(domain, "compute.internal") {
		return host
	}
	return name
}

func sortedKeysOf[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
