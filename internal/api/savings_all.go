package api

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	allSavingsTTL     = time.Minute
	allSavingsTimeout = 90 * time.Second
	minSaving         = 1.0 // a month; less is noise
	largePart         = "volumes far larger than their data"
	downloadsPart     = "downloads that start over and over"

	// onlyRunsOn and onlyRunOn mark the evidence that says what ties a workload to a node.
	onlyRunsOn = " only runs on nodes with "
	onlyRunOn  = " only run on nodes with "

	quietGPUHow = "Share the GPUs between more models, use fewer, or stop them when nobody works."
)

// Saving is one way to pay less.
type Saving struct {
	Kind  string `json:"kind"` // idle-gpu, quiet-gpu, gpu-hours, empty-node, spare-node, cheaper-nodes, right-size, right-size-pool, unused-volumes, large-volumes, quiet-workloads, unasked-model, empty-balancers, shared-balancers, downloads
	Title string `json:"title"`
	// PerMonth is an estimate at today's prices. With UpTo it is what the thing
	// costs now, and how much of it can go is for the owner to say.
	PerMonth float64 `json:"perMonth"`
	UpTo     bool    `json:"upTo,omitempty"`
	// OnlyIf is what has to be true for it to cost anything, when that is not
	// known. Such a cost is in no amount of the cluster.
	OnlyIf string `json:"onlyIf,omitempty"`
	How    string `json:"how"`
	// Mind is what stands in the way or could go wrong.
	Mind   []string `json:"mind"`
	Action string   `json:"action"` // label of the link
	Path   string   `json:"path"`
}

// AllSavings is every saving found, the largest first. They overlap (two of
// them can empty the same node), so there is no total.
type AllSavings struct {
	Savings      []Saving `json:"savings"`
	CostPerMonth float64  `json:"costPerMonth"` // of the cluster; 0 when not known
	// PaceCostPerMonth is the same with the GPU nodes at the hours they ran in
	// the last 7 days, when that is far from it. The savings on GPUs are for those
	// hours and at today's prices too, so they are a part of this amount; Recorded
	// can be for fewer days and at older prices.
	PaceCostPerMonth float64 `json:"paceCostPerMonth,omitempty"`
	// Recorded is what the last whole days really cost, when that is something
	// else than the cluster of now.
	Recorded *CostPeriod `json:"recorded,omitempty"`
	Currency string      `json:"currency"`
	// Pending is what is still being worked out, Missing what could not be.
	Pending   []string `json:"pending"`
	Missing   []string `json:"missing"`
	CheckedAt string   `json:"checkedAt"`
}

type allSavingsCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	last *AllSavings
}

// savingsInput is what the list is built from. A nil report could not be read.
type savingsInput struct {
	symbol    string
	costs     *CostReport
	storage   *StorageReport
	requests  *RequestReport
	attention *AttentionReport
	pools     []recommender.NodePoolCapacityRecommendation
	fitted    []recommender.NodePoolCapacityRecommendation // with requests that fit
	held      []HeldNode
	gpuQuiet  []QuietHours
	gpuWeek   *Saving // GPUs that hardly worked in the last days
	models    []usage.ModelTokens
	servers   []string // namespace/pod of the model servers that run or wait
}

// getAllSavings godoc
// @Summary      Every way found to pay less
// @Description  GPU nodes that hardly work, hours in which no GPU ever works, nearly empty nodes, nodes whose pods fit on the others, cheaper nodes per NodePool, requests that fit what is used, workloads that hardly get any traffic, models nobody asks, load balancers without a pod behind them or that could be one, downloads that start over and over, volumes no pod uses and volumes far larger than their data, with what each is worth a month (estimated), what to do and what stands in the way. The largest first, without a total: they overlap.
// @Tags         recommendations
// @Produce      json
// @Success      200  {object}  AllSavings
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /savings/all [get]
func (s *Server) getAllSavings(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	c.JSON(200, s.allSavings(c.Request.Context()))
}

func (s *Server) allSavings(ctx context.Context) *AllSavings {
	c := &s.savingsAll
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.at) < allSavingsTTL {
		return c.last
	}
	// The result is shared, so one caller going away must not cut it short.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), allSavingsTimeout)
	defer cancel()

	in := savingsInput{symbol: recommender.CurrencySymbol(s.config)}
	pending, missing := []string{}, []string{}
	var costErr, requestErr error
	// Asked before the costs, which hold it: what is read meanwhile is not in them.
	traffic, trafficLoading, trafficErr := s.traffic.get(time.Now())
	switch {
	case trafficLoading:
		pending = append(pending, quietPart)
	case len(traffic) == 0 && trafficErr != nil:
		missing = append(missing, quietPart+" ("+askedAgain+")")
	case len(traffic) == 0:
		missing = append(missing, quietPart+" (Prometheus has no network traffic of pods)")
	}
	in.servers = s.modelServers(ctx)
	if len(in.servers) > 0 { // else Prometheus is not asked
		var loading bool
		in.models, loading = s.modelTokens.get(time.Now())
		switch {
		case loading:
			pending = append(pending, unaskedPart)
		case in.models == nil:
			missing = append(missing, unaskedPart)
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { in.costs, costErr = s.costReport(ctx) })
	// Costs reads it too, and says so when it cannot.
	wg.Go(func() { in.storage, _ = s.storageReport(ctx) })
	wg.Go(func() { in.requests, requestErr = s.requestReport(ctx) })
	wg.Go(func() { in.attention = s.attentionReport(ctx) })
	if s.hasKarpenter() {
		// Only a remark on the savings: without it they are still right.
		wg.Go(func() { in.held, _, _ = s.nodeHolds(ctx) })
	}
	wg.Wait()

	if sized, running := s.savingsNow(); !sized.asOf.IsZero() {
		in.pools, in.fitted = sized.recs, sized.fitted
		if sized.tooEarly() {
			pending = append(pending, "cheaper nodes")
		}
	} else if running {
		pending = append(pending, "cheaper nodes")
	} else if s.hasKarpenter() {
		missing = append(missing, "cheaper nodes")
	}
	// After the costs, which know what a GPU costs. Most clusters have none.
	switch hours, perHour, loading, err := s.gpuHistory.get(time.Now()); {
	case loading:
		pending = append(pending, gpuHoursPart)
	case err != nil && len(hours) == 0:
		missing = append(missing, gpuHoursPart)
	case len(hours) > 0 && perHour <= 0:
		missing = append(missing, gpuPricePart)
	default:
		in.gpuQuiet, in.gpuWeek = quietHours(hours, perHour), quietWeekSaving(hours, perHour)
	}
	if costErr != nil {
		in.costs = nil
		missing = append(missing, "costs and volumes")
	} else if in.costs.PricesLoading {
		pending = append(pending, "volume prices")
	}
	if in.storage != nil && in.storage.GrowthUnknown {
		missing = append(missing, largePart+" ("+askedAgain+")")
	}
	if s.network != nil && in.costs != nil && in.costs.Network == nil {
		if s.network.failed() {
			missing = append(missing, downloadsPart+" ("+askedAgain+")")
		} else {
			pending = append(pending, downloadsPart)
		}
	}
	if in.costs != nil && in.costs.balancersUnknown {
		missing = append(missing, "some load balancers")
	}
	switch {
	case requestErr != nil || s.usageHistory == nil:
		missing = append(missing, "requests that fit")
	case in.requests.Loading || in.requests.PoolsPending:
		pending = append(pending, "requests that fit")
	}

	r := &AllSavings{Savings: listSavings(in), Currency: recommender.Currency(s.config), Pending: pending, Missing: missing, CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	if in.costs != nil {
		r.CostPerMonth, r.PaceCostPerMonth = in.costs.CostPerMonth, in.costs.atPace()
		if in.costs.ranOtherwise() {
			p := *in.costs.Recorded
			p.Holders = nil // /costs has them
			r.Recorded = &p
		}
	}
	c.last, c.at = r, time.Now()
	if len(pending)+len(missing) > 0 {
		c.at = time.Now().Add(10*time.Second - allSavingsTTL) // look again soon
	}
	return r
}

func listSavings(in savingsInput) []Saving {
	out := []Saving{}
	add := func(x Saving) {
		if x.PerMonth >= minSaving {
			out = append(out, x)
		}
	}
	if in.attention != nil {
		for _, item := range in.attention.Items {
			x := Saving{Title: item.Title, PerMonth: item.CostPerHour * hoursPerMonth, UpTo: true, Action: item.Action, Path: item.Path}
			switch item.Kind {
			case "gpu-quiet":
				x.Kind = "quiet-gpu"
				x.How = quietGPUHow
				x.Mind = []string{"This is one day: look at a normal one first.", "A loaded model holds its GPU also when nobody asks it anything."}
			case "gpu-idle":
				x.Kind = "idle-gpu"
				x.How = "No pod uses its GPUs: remove the node, or let it go when nothing needs it."
				x.Mind = []string{"A pod that asks for a GPU later waits for a node to start."}
			case "node-nearly-empty":
				x.Kind = "empty-node"
				x.How = "Let its pods run on other nodes; Karpenter then removes it."
				for _, e := range item.Evidence {
					if strings.Contains(e, onlyRunsOn) || strings.Contains(e, onlyRunOn) {
						x.Mind = append(x.Mind, e)
					}
				}
				if len(x.Mind) > 0 {
					x.How = "Change what ties its pods to it, the node selector of the workloads below, so they can run on other nodes; Karpenter then removes it."
				}
				x.Mind = append(x.Mind, "If jobs come and go there, they need a node while they run, and wait for it to start.")
			case "downloads":
				x.Kind, x.PerMonth = "downloads", item.worth
				x.OnlyIf = "if it came through a NAT gateway"
				x.How = "Find out why they start again and stop that, or keep what they download in a registry or a cache in your network."
				x.Mind = append(slices.Clone(item.Evidence), "What comes by a VPC endpoint or to a node with a public address does not pay for a NAT gateway.")
			default:
				continue
			}
			add(x)
		}
	}
	if in.gpuWeek != nil && !slices.ContainsFunc(out, func(x Saving) bool { return x.Kind == "quiet-gpu" || x.Kind == "idle-gpu" }) {
		add(*in.gpuWeek)
	}
	if len(in.gpuQuiet) > 0 {
		add(quietHoursSaving(in.gpuQuiet))
	}
	for _, r := range in.pools {
		if !r.HasRecommendation || len(r.RecommendedInstanceTypes) == 0 {
			continue
		}
		mind := append([]string{}, r.RiskReasons...)
		if note := averageNote(r); note != "" {
			mind = append([]string{note}, mind...)
		}
		if held, all := heldIn(in.held, r.NodePoolName); held > 0 {
			mind = append(mind, fmt.Sprintf("Karpenter cannot move %d of its %s now: see Disruptions.", held, count(all, "node")))
		}
		if less := lessWhenFitted(r, in.fitted); less != "" {
			mind = append(mind, less)
		}
		add(Saving{
			Kind: "cheaper-nodes", Title: "Cheaper nodes for NodePool " + r.NodePoolName, PerMonth: savesPerMonth(r),
			How:  fmt.Sprintf("%d × %s would hold its pods, instead of %s.", r.RecommendedNodes, r.RecommendedInstanceTypes[0], strings.Join(r.CurrentInstanceTypes, ", ")),
			Mind: mind, Action: "See the change", Path: pathTo("/optimize/recommendations", "pool", r.NodePoolName),
		})
	}
	// Does not need the days of use: it is about the requests of today.
	// Without readings /costs has the same.
	var spare NodesToSpare
	if in.requests != nil {
		spare = in.requests.SpareNow
	} else if in.costs != nil && in.costs.Spare != nil {
		spare = *in.costs.Spare
	}
	pools, groups := splitSpare(spare)
	known := in.requests != nil && !in.requests.Loading && in.requests.Days > 0
	if pools.Nodes > 0 {
		x := spareSaving(pools, in.held, known)
		if known {
			if fit, _ := splitSpare(in.requests.SpareAfter); fit.Nodes < pools.Nodes {
				x.Mind = append(x.Mind, "Some pods use more than they request: with requests that fit, "+goText(fit.Nodes)+". See Requests.")
			}
		}
		add(x)
	}
	// Karpenter goes by requests, but making a node group smaller is somebody's
	// decision: only what also fits with the use that was measured is a saving.
	switch {
	case known:
		for _, g := range alsoFits(groups, in.requests.SpareAfter.Groups) {
			add(groupSaving(g, true))
		}
	case in.requests == nil || !in.requests.Loading: // else wait for the use
		for _, g := range groups {
			add(groupSaving(g, false))
		}
	}
	if r := in.requests; r != nil && !r.Loading && r.Days > 0 && r.SpareAfter.Nodes > r.SpareNow.Nodes {
		nodes := r.SpareAfter.Nodes - r.SpareNow.Nodes
		mind := []string{fmt.Sprintf("Read from %s of use. A peak that did not happen in that time is not seen.", count(r.Days, "whole day"))}
		// Smaller requests alone do not remove a node that something holds.
		var more []string
		for _, name := range r.SpareAfter.Names {
			if !slices.Contains(r.SpareNow.Names, name) {
				more = append(more, name)
			}
		}
		mind = append(mind, whatKeeps(more, in.held, true)...)
		for _, g := range r.SpareAfter.Groups {
			if slices.ContainsFunc(g.Names, func(n string) bool { return slices.Contains(more, n) }) {
				mind = append(mind, "Node group "+g.Name+" is not Karpenter's: its size has to be lowered, by hand or by its autoscaler.")
			}
		}
		add(Saving{
			Kind: "right-size", Title: "Requests that fit what is used", PerMonth: r.SpareAfter.CostPerMonth - r.SpareNow.CostPerMonth,
			How:  fmt.Sprintf("Lower what workloads request and do not use, raise what is too low: %s could go.", count(nodes, "node")),
			Mind: mind, Action: "See the requests", Path: "/optimize/requests",
		})
	}
	if r := in.requests; r != nil && !r.Loading && r.Days > 0 {
		for _, p := range r.Pools {
			add(fittedPoolSaving(p, r.Days, in.held))
		}
	}
	if in.costs != nil {
		add(quietSaving(in.costs, in.symbol))
		for _, x := range unaskedSavings(in.models, in.servers, in.costs, in.symbol) {
			add(x)
		}
		for _, x := range balancerSavings(in.costs.LoadBalancers) {
			add(x)
		}
		volumes := 0
		for _, n := range in.costs.Namespaces {
			volumes += n.UnusedVolumes
		}
		add(Saving{
			Kind: "unused-volumes", Title: count(volumes, "volume") + " no pod uses", PerMonth: in.costs.UnusedVolumesPerMonth,
			How:    "Delete the ones nobody needs.",
			Mind:   []string{"A job, or a workload scaled to zero, may still need its volume. A deleted volume does not come back."},
			Action: "See the volumes", Path: pathTo("/cluster/storage", "show", "unused"),
		})
	}
	if in.storage != nil {
		sum := in.storage.Summary
		title := "1 volume is far larger than its data"
		if sum.Oversized != 1 {
			title = count(sum.Oversized, "volume") + " are far larger than their data"
		}
		add(Saving{
			Kind: "large-volumes", Title: title, PerMonth: sum.OversizedSavePerMonth,
			How: "Copy the data to a smaller volume. A volume can grow but not shrink.",
			Mind: []string{
				fmt.Sprintf("Each would keep room for twice its data now and %d days of growth, at least %.0f GiB. The growth is read from %s only.", growthRoomDays, volumeMinGiB, count(sum.GrowthDays, "day")),
				"What uses a volume stops while its data is copied, unless it can replace its replicas one by one.",
			},
			Action: "See the volumes", Path: pathTo("/cluster/storage", "show", "large"),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PerMonth > out[j].PerMonth })
	return out
}

const spareNote = "Worked out from requests, by zone and architecture. Affinity, spread and the limit of pods per node are not looked at."

// splitSpare takes the nodes of node groups out, so what is left is Karpenter's.
func splitSpare(all NodesToSpare) (pools NodesToSpare, groups []GroupToSpare) {
	pools = NodesToSpare{Nodes: all.Nodes, CostPerMonth: all.CostPerMonth, Tight: all.Tight}
	inGroup := map[string]bool{}
	for _, g := range all.Groups {
		pools.Nodes -= g.Nodes
		pools.CostPerMonth -= g.CostPerMonth
		for _, n := range g.Names {
			inGroup[n] = true
		}
	}
	for _, n := range all.Names {
		if !inGroup[n] {
			pools.Names = append(pools.Names, n)
		}
	}
	return pools, all.Groups
}

// alsoFits is, for each group, what could go both with the requests of today and
// with the ones that fit the use.
func alsoFits(now, fit []GroupToSpare) []GroupToSpare {
	var out []GroupToSpare
	for _, g := range now {
		i := slices.IndexFunc(fit, func(f GroupToSpare) bool { return f.Name == g.Name })
		if i < 0 {
			continue
		}
		if fit[i].Nodes < g.Nodes {
			g = fit[i]
		}
		out = append(out, g)
	}
	return out
}

func goText(nodes int) string {
	if nodes == 0 {
		return "no node could go"
	}
	return "only " + count(nodes, "node") + " could go"
}

// groupSaving is the nodes that could go from a node group without Karpenter,
// where nothing happens until its size is lowered. measured says that it also
// fits with what pods really use.
func groupSaving(g GroupToSpare, measured bool) Saving {
	x := Saving{
		Kind: "spare-node", PerMonth: g.CostPerMonth,
		Title:  "Node group " + g.Name + " could be 1 node smaller",
		Action: "See the nodes", Path: "/cluster/nodes",
	}
	its := "Its pods"
	if g.Nodes > 1 {
		x.Title = fmt.Sprintf("Node group %s could be %d nodes smaller", g.Name, g.Nodes)
		its = "Their pods"
	}
	x.How = its + " fit on the other nodes of the group. Lower its size, or the minimum of its autoscaler if that is what keeps it."
	named := make([]string, len(g.Names))
	for i, n := range g.Names {
		named[i] = shortNode(n)
	}
	use := "It also fits with requests raised to what pods really used."
	if !measured {
		use = "What pods really use is not known here. Look at it first: it can be more than they request."
	}
	x.Mind = []string{
		"Counted without " + names(named) + ". The provider may remove another node of the group: drain the one you want to go first.",
		use,
		"One node per zone stays. A node less also means less room when another one fails.",
		spareNote,
	}
	return x
}

// spareSaving is the nodes that could go without any change of requests, with
// what keeps Karpenter from removing them. known: the use over days was read, so
// it can say which requests are too high.
func spareSaving(spare NodesToSpare, held []HeldNode, known bool) Saving {
	x := Saving{
		Kind: "spare-node", PerMonth: spare.CostPerMonth,
		Title:  "The pods of 1 node fit on the other nodes of its NodePool",
		How:    "Let its pods move: Karpenter then removes the node.",
		Action: "See what holds each node", Path: "/cluster/disruptions",
	}
	word := "node"
	if spare.Nodes > 1 {
		word = "nodes"
		x.Title = fmt.Sprintf("The pods of %d nodes fit on the other nodes of their NodePools", spare.Nodes)
		x.How = "Let their pods move: Karpenter then removes the nodes."
	}
	if steps := stepsToFree(spare.Names, held); steps != "" {
		x.How = steps + " Karpenter then removes the " + word + "."
	}
	refused := 0
	var tight []string
	for _, h := range held {
		if !slices.Contains(spare.Names, h.Name) || !noRoomFound(h) {
			continue
		}
		refused++
		for _, t := range spare.Tight {
			if t.Node == h.Name {
				tight = append(tight, t.text(known))
			}
		}
	}
	if refused > 0 {
		x.UpTo = true
		if len(tight) == refused {
			x.How = strings.Join(tight, " ") + " With more room Karpenter can move them and remove the " + word + "."
		} else if refused == spare.Nodes {
			x.How = "Find out what ties the pods to it, such as affinity, spread, a volume or a taint. By requests alone they fit, but Karpenter looked and found no room for them."
		}
	}
	x.Mind = append(whatKeeps(spare.Names, held, false), spareNote)
	return x
}

// noRoomFound says that Karpenter looked at a node, and that its pods need
// another one in its place: it only writes that it cannot swap a node after it
// found that it cannot remove it either. A node that something holds is not
// looked at, so what it wrote there is from before.
func noRoomFound(n HeldNode) bool {
	return (n.Why == kubernetes.HoldSpotOff || n.Why == kubernetes.HoldSpotChoice || n.Why == kubernetes.HoldFits) && whatHolds(n) == ""
}

// stepsToFree is what has to change before Karpenter can remove the nodes;
// empty when nothing known holds them.
func stepsToFree(nodes []string, held []HeldNode) string {
	budgets, annotated, pools, restless := map[string]bool{}, false, map[string]bool{}, map[string]bool{}
	databases, made := map[string]bool{}, map[string]bool{}
	for _, n := range held {
		if !slices.Contains(nodes, n.Name) {
			continue
		}
		for _, h := range n.Holds {
			switch {
			case h.Kind == kubernetes.HoldBudget && h.Object != "":
				namespace, _, _ := strings.Cut(h.Object, "/")
				switch {
				case h.Maker == nil:
					budgets[h.Object] = true
				case h.Maker.CloudNativePG():
					databases[namespace+"/"+h.Maker.Name] = true
				default:
					made[h.Object+" in "+h.Maker.Kind+" "+h.Maker.Name] = true
				}
			case h.Kind == kubernetes.HoldAnnotation:
				annotated = true
			case h.Kind == kubernetes.HoldPolicy:
				pools[n.NodePool] = true
			case h.Kind == kubernetes.HoldRestless:
				restless[n.NodePool] = true
			}
		}
	}
	var steps []string
	if len(budgets) > 0 {
		steps = append(steps, "Let the disruption budget of "+names(sortedKeysOf(budgets))+" allow a pod to go, with one more replica if there is only one.")
	}
	if len(databases) > 0 {
		steps = append(steps, "If it may stop while its pod moves, set spec.enablePDB: false in the Cluster of CloudNativePG "+names(sortedKeysOf(databases))+": the operator puts its budget back when only that is changed, and a replica does not free the primary.")
	}
	if len(made) > 0 {
		steps = append(steps, "Change the disruption budget "+names(sortedKeysOf(made))+", whose operator makes it, so that it allows a pod to go.")
	}
	if annotated {
		steps = append(steps, "Take karpenter.sh/do-not-disrupt off the pods that can move, or wait for them to end.")
	}
	if len(pools) > 0 {
		steps = append(steps, "Turn on consolidation in NodePool "+names(sortedKeysOf(pools))+".")
	}
	if len(restless) > 0 {
		steps = append(steps, "Shorten consolidateAfter in NodePool "+names(sortedKeysOf(restless))+" to less than the time between the pods that start there, or start them less often.")
	}
	return strings.Join(steps, " ")
}

// whatKeeps is a sentence for each node with what keeps Karpenter from removing
// it. With onlyHeld the nodes that nothing holds are left out.
func whatKeeps(nodes []string, held []HeldNode, onlyHeld bool) []string {
	byName := map[string]HeldNode{}
	for _, h := range held {
		byName[h.Name] = h
	}
	var out []string
	for _, name := range nodes {
		h, known := byName[name]
		node := "Node " + shortNode(name)
		if h.NodePool != "" {
			node += " of NodePool " + h.NodePool
		}
		switch why := whatHolds(h); {
		case why != "":
			out = append(out, node+" stays because of "+why+".")
		case onlyHeld:
		case known && noRoomFound(h):
			out = append(out, node+": Karpenter looked at it in the last hours and found that its pods need a new node in its place.")
		case known:
			out = append(out, node+": Karpenter named nothing lately that keeps it, so it may go by itself.")
		default:
			out = append(out, node+".")
		}
	}
	if more := len(out) - maxNames; more > 0 {
		out = append(out[:maxNames], fmt.Sprintf("And %d more.", more))
	}
	return out
}

// whatHolds says what keeps Karpenter from touching a node at all; empty when
// nothing does.
func whatHolds(n HeldNode) string {
	var budgets, pods, restless []string
	policy, blocked := false, false
	for _, h := range n.Holds {
		switch {
		case h.Kind == kubernetes.HoldBudget && h.Object != "":
			budget := h.Object
			if h.Covers != nil {
				budget += " (for " + count(*h.Covers, "pod") + ")"
			}
			budgets = append(budgets, budget)
		case h.Kind == kubernetes.HoldAnnotation && h.Object != "":
			pods = append(pods, h.Object)
		case h.Kind == kubernetes.HoldPolicy:
			policy = true
		case h.Kind == kubernetes.HoldRestless:
			restless = append(restless, h.Object)
		case h.Kind == kubernetes.HoldBudget || h.Kind == kubernetes.HoldAnnotation || h.Kind == kubernetes.HoldBlocked:
			blocked = true
		}
	}
	var why []string
	if len(budgets) > 0 {
		word := "the disruption budget "
		if len(budgets) > 1 {
			word = "the disruption budgets "
		}
		why = append(why, word+names(budgets))
	}
	if len(pods) > 0 {
		why = append(why, "karpenter.sh/do-not-disrupt on "+names(pods))
	}
	if policy {
		why = append(why, "its NodePool, which has consolidation off")
	}
	if len(restless) > 0 {
		why = append(why, "the pods that start on it all the time ("+names(restless)+"), as Karpenter first waits for a while without a change")
	}
	if len(why) == 0 && blocked {
		why = append(why, "something that blocks its disruption")
	}
	return strings.Join(why, ", and ")
}

// heldIn counts the nodes of a pool, and those Karpenter cannot touch.
func heldIn(nodes []HeldNode, pool string) (held, all int) {
	for _, n := range nodes {
		if n.NodePool != pool {
			continue
		}
		all++
		if w := holdWeight[n.Why]; w > 0 && w <= holdWeight[kubernetes.HoldPolicy] {
			held++
		}
	}
	return held, all
}

// allSavingsText is the list for find_savings over MCP.
func allSavingsText(r *AllSavings, symbol string, link func(string) string) string {
	var b strings.Builder
	if len(r.Savings) == 0 {
		b.WriteString("No saving found.\n")
	} else {
		b.WriteString("Ways to pay less, the largest first. Estimated, and they overlap: do not add them up.\n")
	}
	if r.PaceCostPerMonth > 0 {
		fmt.Fprintf(&b, "With the GPU nodes at the hours they ran in the last %d days, the cluster costs %s%s a month at today's prices. ", usage.GPUHourDays, symbol, whole(r.PaceCostPerMonth))
	}
	if p := r.Recorded; p != nil {
		fmt.Fprintf(&b, "They are for the nodes of now, %s%s a month. The cluster really ran at %s%s a month over the %s recorded from %s to %s: nodes that are away now can have savings of their own.", symbol, whole(r.CostPerMonth), symbol, whole(p.CostPerMonth), count(p.Days, "whole day"), p.From, p.To)
	}
	if r.PaceCostPerMonth > 0 || r.Recorded != nil {
		b.WriteString("\n")
	}
	for i, x := range r.Savings {
		upTo := ""
		if x.UpTo {
			upTo = "up to "
		}
		onlyIf := ""
		if x.OnlyIf != "" {
			onlyIf = ", " + x.OnlyIf + " (not known, and in no cost of the cluster)"
		}
		fmt.Fprintf(&b, "%d. %s: %s%s%s a month%s. %s %s %s: %s\n", i+1, x.Title, upTo, symbol, whole(x.PerMonth), onlyIf, x.How, strings.Join(x.Mind, " "), x.Action, link(x.Path))
	}
	if len(r.Pending) > 0 {
		fmt.Fprintf(&b, "Still being worked out: %s. Ask again in a minute.\n", strings.Join(r.Pending, ", "))
	}
	if len(r.Missing) > 0 {
		fmt.Fprintf(&b, "Could not be worked out: %s.\n", strings.Join(r.Missing, ", "))
	}
	return b.String()
}
