package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/recommender"
)

// minPaceShare is the part of the month from which a difference is worth
// saying. The frontend uses the same one (paceNotes in lib/costs.js).
const minPaceShare = 0.05

func (s *Server) mcpExplainCosts(ctx context.Context, in explainCostsArgs) (string, error) {
	if in.Days != 0 || in.ShareFree || strings.TrimSpace(in.Find+in.Month+in.Day) != "" {
		return s.mcpSpent(in)
	}
	s.awaitUsage(ctx)
	report, err := s.costReport(ctx)
	if err != nil {
		return "", err
	}
	var history *CostHistory
	if s.costHistory != nil {
		// What changed is extra: without it the rest still answers.
		history, _ = s.costHistoryReport(time.Now().UTC())
	}
	return costsText(report, history, strings.TrimSpace(in.Namespace), recommender.CurrencySymbol(s.config), s.link)
}

// mcpSpent answers for some recorded days.
func (s *Server) mcpSpent(in explainCostsArgs) (string, error) {
	if s.costHistory == nil {
		return "", errors.New("no costs are recorded here")
	}
	now, days := time.Now(), in.Days
	if days == 0 {
		days = spentDays
	}
	period, err := newSpentPeriod(now, days, in.Month, in.Day)
	if err != nil {
		return "", err
	}
	filter, err := newSpentFilter(in.Namespace, in.Find)
	if err != nil {
		return "", err
	}
	rows, err := s.spentRows(period)
	if err != nil {
		return "", err
	}
	filter, podOf := filter.forPod(rows, in.Find)
	var asked []string
	q := url.Values{}
	switch month, day := strings.TrimSpace(in.Month), strings.TrimSpace(in.Day); {
	case month != "":
		q.Set("month", month)
	case day != "":
		q.Set("day", day)
	default:
		q.Set("days", strconv.Itoa(days))
	}
	if filter.namespace != "" {
		asked = append(asked, "namespace "+filter.namespace)
		q.Set("namespace", filter.namespace)
	}
	if filter.find != nil {
		find := strings.TrimSpace(in.Find)
		if podOf != "" {
			asked = append(asked, fmt.Sprintf("%s, the workload of the pod %s, with all its pods,", podOf, find))
		} else {
			asked = append(asked, fmt.Sprintf("the workloads that match %q", find))
		}
		q.Set("find", find)
	}
	if in.ShareFree {
		rows = shareFree(rows)
		q.Set("share", "free")
	}
	spent := s.spent(rows, filter, now, period)
	spent.FreeShared = in.ShareFree
	s.addBefore(spent, rows, filter, now, period, strings.TrimSpace(in.Month) != "")
	currency := recommender.CurrencySymbol(s.config)
	if len(spent.Rows) > 0 {
		spent.daysText = spentDaysText(rows, filter, spent.Days, now.UTC().Format(costhistory.DayLayout), func(v float64) string { return moneyText(currency, v) })
	}
	return spentText(spent, strings.Join(asked, ", "), currency, s.link("/cluster/spend?"+q.Encode())), nil
}

func costsText(r *CostReport, h *CostHistory, namespace, currency string, link func(string) string) (string, error) {
	if r.CostPerMonth <= 0 {
		return "", errors.New(strings.TrimSpace("no node or volume has a known price. " + strings.Join(r.Notes, " ")))
	}
	money := func(v float64) string { return moneyText(currency, v) }
	var b strings.Builder
	split := r.CostSplit
	kg := r.carbon.kgByWorkload()
	if namespace != "" {
		ns, err := findNamespace(r, namespace)
		if err != nil {
			return "", err
		}
		split = ns.CostSplit
		fmt.Fprintf(&b, "Namespace %s holds about %s of the %s a month the cluster costs (%s).\n", ns.Name, money(ns.total()), money(r.CostPerMonth), splitText(ns.CostSplit, money))
		if ns.UnusedVolumes > 0 {
			fmt.Fprintf(&b, "%s not used by any pod: %s.\n", isAreCount(ns.UnusedVolumes, "volume"), money(ns.UnusedVolumesPerMonth))
		}
		for _, l := range r.LoadBalancers {
			if l.Namespace == ns.Name && l.CostPerMonth != nil {
				fmt.Fprintf(&b, "Load balancer of %s (%s): %s, without its traffic.\n", l.Name, l.Type, money(*l.CostPerMonth))
			}
		}
		if part := kg[[2]string{ns.Name}]; part > 0 {
			fmt.Fprintf(&b, "Its part of the estimated footprint of the nodes is %.1f of %.1f kg CO2e a month.\n", part, r.carbon.KgPerMonth)
		}
		for i, w := range ns.Workloads {
			if i == mcpMaxLines {
				fmt.Fprintf(&b, "...and %s more\n", count(len(ns.Workloads)-i, "workload"))
				break
			}
			fmt.Fprintf(&b, "- %s, %s: %s (%s)%s%s%s\n", w.Name, count(w.Pods, "pod"), money(w.CostPerMonth), splitText(w.CostSplit, money), useText(w.WorkloadUse), kgText(kg[[2]string{ns.Name, w.Name}]), keepsText(w.Keeps, money))
		}
	} else {
		fmt.Fprintf(&b, "The cluster costs about %s a month at its current size: %s for %s", money(r.CostPerMonth), money(r.NodesPerMonth), count(r.Nodes-r.UnpricedNodes, "node"))
		switch {
		case r.StoragePerMonth > 0:
			fmt.Fprintf(&b, " and %s for volumes.\n", money(r.StoragePerMonth))
		case r.UnpricedVolumes > 0:
			fmt.Fprintf(&b, ". %s not in it, without a known price.\n", isAreCount(r.UnpricedVolumes, "volume"))
		default:
			b.WriteString(".\n")
		}
		spotGuessText(&b, r.SpotGuess, money)
		paceText(&b, r, money)
		gpuText(&b, r.GPU, money)
		b.WriteString("It pays for:\n")
		for _, part := range []struct {
			what  string
			value float64
		}{
			{"really used", r.UsedPerMonth},
			{"requested and not used", r.IdlePerMonth},
			{"GPUs held by pods while they did nothing", r.GPUIdlePerMonth},
			{"requested, use not measured", r.UnmeasuredPerMonth},
			{"free room on nodes", r.FreePerMonth},
			{"volumes no pod uses", r.UnusedVolumesPerMonth},
			{"load balancers, without their traffic", r.LoadBalancersPerMonth},
			{"answers of routes to the internet", r.InternetPerMonth},
			{"not split, size of the node unknown", r.UnsplitPerMonth},
		} {
			if part.value > 0 {
				fmt.Fprintf(&b, "- %s (%s) %s\n", money(part.value), sharePercent(part.value, r.CostPerMonth), part.what)
			}
		}
		idleText(&b, r, money)
		heldText(&b, r.Recorded, money)
		b.WriteString("Who holds it now, by namespace:\n")
		var list []NamespaceCost
		for _, ns := range r.Namespaces {
			if ns.total() > 0 {
				list = append(list, ns)
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			return list[i].total() > list[j].total()
		})
		for i, ns := range list {
			if i == mcpMaxLines {
				fmt.Fprintf(&b, "...and %s more\n", count(len(list)-i, "namespace"))
				break
			}
			fmt.Fprintf(&b, "- %s: %s", orText(ns.Name, "no namespace"), money(ns.total()))
			if ns.CostPerMonth > 0 {
				fmt.Fprintf(&b, " (%s)", splitText(ns.CostSplit, money))
			}
			b.WriteString(kgText(kg[[2]string{ns.Name}]) + "\n")
		}
		if len(r.FreeRoom) > 0 {
			b.WriteString("Free room, by NodePool or node group:\n")
			for i, p := range r.FreeRoom {
				if i == mcpMaxLines {
					fmt.Fprintf(&b, "...and %d more\n", len(r.FreeRoom)-i)
					break
				}
				fmt.Fprintf(&b, "- %s: %s of the %s its %s\n", poolText(p), money(p.CostPerMonth), money(p.PoolPerMonth), costsVerb(p.Nodes))
			}
		}
		changeText(&b, h, money)
		carbonText(&b, r.carbon)
	}

	networkText(&b, r.Network, namespace, money)
	b.WriteString("Estimated from today's prices for 730 hours. It is not the bill: discounts, traffic between zones, snapshots and the control plane are not in it.\n")
	if r.UsageWindow != "" {
		fmt.Fprintf(&b, "Really used is measured: %s for CPU and memory, the data in them now for volumes.\n", r.UsageWindow)
	}
	for _, note := range r.Notes {
		b.WriteString(note + "\n")
	}
	if split.GPUIdlePerMonth > 0 {
		b.WriteString("The GPU part follows how long the GPUs of each node worked in the last 24 hours. What each workload did with them is not measured, and a loaded model needs its GPU between requests too.\n")
	}
	b.WriteString("Requesting less only saves money when it leaves a node empty or a smaller one is enough.\n")
	if namespace != "" {
		fmt.Fprintf(&b, "See it: %s\n", link(pathTo("/cluster/costs", "namespace", namespace)))
	} else {
		fmt.Fprintf(&b, "Ask for one namespace to see its workloads. See it: %s\n", link("/cluster/costs"))
	}
	return b.String(), nil
}

// idleText says what workloads without a pod on a node cost: their volumes are
// paid for all the same.
func idleText(b *strings.Builder, r *CostReport, money func(float64) string) {
	n, cost := 0, 0.0
	var list []string
	for _, ns := range r.Namespaces {
		for _, w := range ns.Workloads {
			if w.Pods == 0 && w.CostPerMonth > 0 {
				n++
				cost += w.CostPerMonth
				list = append(list, ns.Name+"/"+w.Name)
			}
		}
	}
	if n > 0 {
		fmt.Fprintf(b, "%s without a pod on a node now, but %s a month goes to the volumes: %s.\n", isAreCount(n, "workload"), money(cost), names(list))
	}
}

func findNamespace(r *CostReport, name string) (*NamespaceCost, error) {
	var known []string
	for i := range r.Namespaces {
		if r.Namespaces[i].total() <= 0 {
			continue
		}
		if r.Namespaces[i].Name == name {
			return &r.Namespaces[i], nil
		}
		if r.Namespaces[i].Name != "" {
			known = append(known, r.Namespaces[i].Name)
		}
	}
	sort.Strings(known)
	return nil, fmt.Errorf("namespace %q holds no node, volume or load balancer that has a price; these do: %s", name, strings.Join(known, ", "))
}

// splitText says what an amount pays for, only the parts there are.
func splitText(c CostSplit, money func(float64) string) string {
	var parts []string
	if c.UsedPerMonth > 0 || c.IdlePerMonth > 0 || c.GPUIdlePerMonth > 0 {
		parts = append(parts, money(c.UsedPerMonth)+" really used")
	}
	if c.IdlePerMonth > 0 || (c.UsedPerMonth > 0 && c.GPUIdlePerMonth == 0) {
		parts = append(parts, money(c.IdlePerMonth)+" not used")
	}
	if c.GPUIdlePerMonth > 0 {
		parts = append(parts, money(c.GPUIdlePerMonth)+" for GPUs while they did nothing")
	}
	if c.UnmeasuredPerMonth > 0 {
		parts = append(parts, money(c.UnmeasuredPerMonth)+" not measured")
	}
	if len(parts) == 0 {
		return "nothing held by its pods"
	}
	return strings.Join(parts, ", ")
}

// keepsText says that nodes are there for one workload alone.
func keepsText(k *NodesToSpare, money func(float64) string) string {
	if k == nil {
		return ""
	}
	return fmt.Sprintf(". Without it %s could go, about %s a month", count(k.Nodes, "node"), money(k.CostPerMonth))
}

// useText is what the measured pods and volumes use, next to what they have.
func useText(u WorkloadUse) string {
	text := ""
	if u.GPUMemoryGiB > 0 {
		text = fmt.Sprintf(", holds %.1f GiB of GPU memory", u.GPUMemoryGiB)
	} else if u.GPUs > 0 {
		text = ", holds " + count(int(math.Ceil(u.GPUs)), "GPU")
	}
	if u.MeasuredPods > 0 {
		text += fmt.Sprintf(", uses %.2f of %.2f cores and %.1f of %.1f GiB of memory requested", u.CPUUsed, u.MeasuredCPURequested, u.MemoryUsed, u.MeasuredMemoryRequested)
	}
	if u.MeasuredVolumeGiB > 0 {
		text += fmt.Sprintf(", %.0f of %.0f GiB of volumes full", u.VolumeUsedGiB, u.MeasuredVolumeGiB)
	}
	return text
}

// gpuText says how much the GPU nodes cost and work. Their use cannot be split
// by workload: pods can share a card, and only the card is measured.
func gpuText(b *strings.Builder, g *GPUCost, money func(float64) string) {
	if g == nil {
		return
	}
	fmt.Fprintf(b, "%s of it is for %s with %s. ", money(g.CostPerMonth), count(g.Nodes, "GPU node"), count(int(g.GPUs), "GPU"))
	if g.BusyPercent == nil {
		b.WriteString("How much they work is not measured: it needs the DCGM exporter in Prometheus.\n")
		return
	}
	fmt.Fprintf(b, "Measured: the GPUs worked %s of the time in the last 24 hours.", busyText(*g.BusyPercent))
	if g.MeasuredNodes < g.Nodes {
		fmt.Fprintf(b, " That is of %d of the nodes.", g.MeasuredNodes)
	}
	b.WriteString("\n")
}

// ranOtherwise is when the last days really cost something else than the
// cluster of now, because nodes come and go.
func (r *CostReport) ranOtherwise() bool {
	if r.Recorded == nil {
		return false
	}
	now := r.CostPerMonth
	for kind, cost := range map[string]float64{costhistory.Balancers: r.LoadBalancersPerMonth, costhistory.Internet: r.InternetPerMonth} {
		if !slices.ContainsFunc(r.Recorded.Holders, func(h CostHolder) bool { return h.Kind == kind }) {
			now -= cost // not recorded on those days
		}
	}
	return math.Abs(r.Recorded.CostPerMonth-now) >= now*minPaceShare
}

// leftOutText says what the amount of the recorded days does not have, and which
// of them were not recorded; leftOutNote in the frontend's lib/costs.js.
func leftOutText(p *CostPeriod) string {
	text := ""
	if p.Filled > 0 {
		text = fmt.Sprintf(" Of those days %d were before this was installed, and worked out from Prometheus.", p.Filled)
	}
	for _, kind := range lateKinds {
		if from := p.LeftOut[kind]; from != "" {
			text += fmt.Sprintf(" The %s, recorded since %s, is not in it yet.", map[string]string{costhistory.Balancers: "cost of load balancers", costhistory.Internet: "cost of internet traffic"}[kind], from)
		}
	}
	return text
}

// heldText names who held most of what the last days really cost. At night,
// without the GPU nodes, those of now can be a small part of it.
func heldText(b *strings.Builder, p *CostPeriod, money func(float64) string) {
	if p == nil || len(p.Holders) == 0 {
		return
	}
	fmt.Fprintf(b, "Who held it on the %s recorded from %s to %s, at %s a month in all, the hours each was not there counted as free:\n", count(p.Days, "whole day"), p.From, p.To, money(p.CostPerMonth))
	for _, h := range p.Holders[:min(len(p.Holders), maxHeld)] {
		known := spentKnown{h.CostPerMonth, h.MeasuredPerMonth, h.UsedPerMonth}
		fmt.Fprintf(b, "- %s: %s (%s)%s\n", moveName(CostMove{Kind: h.Kind, Namespace: h.Namespace, Name: h.Name}), money(h.CostPerMonth), sharePercent(h.CostPerMonth, p.CostPerMonth), known.part(money))
	}
	if n := len(p.Holders) - maxHeld; n > 0 {
		fmt.Fprintf(b, "- and %d more\n", n)
	}
}

// maxHeld is how many of them it names.
const maxHeld = 8

// paceText says when the month at its current size is not what the cluster
// really costs, because nodes come and go.
func paceText(b *strings.Builder, r *CostReport, money func(float64) string) {
	// The hours of a week of the GPU nodes say more than fewer days of all.
	if p := r.Recorded; p != nil && (r.GPUPace == nil || p.Days >= costPeriodDays) && r.ranOtherwise() {
		fmt.Fprintf(b, "It really ran at %s a month over the %s recorded from %s to %s, with the nodes that came and went.%s\n", money(p.CostPerMonth), count(p.Days, "whole day"), p.From, p.To, leftOutText(p))
	}
	if r.Recorded != nil && r.Recorded.Days >= costPeriodDays {
		return
	}
	newNodes := r.NewNodesPerMonth
	if p := r.GPUPace; p != nil {
		newNodes -= p.NewPerMonth
		total := money(r.atPace())
		if p.NowPerMonth == 0 {
			fmt.Fprintf(b, "No GPU node runs now, so none is counted. At the hours they ran in the last %d days (measured) they cost %s a month, %s in all.\n", p.Days, money(p.CostPerMonth), total)
		} else {
			fmt.Fprintf(b, "The GPU nodes come and go: %s a month is as if those of now ran all month. At the hours they ran in the last %d days (measured) they cost %s, and the whole %s.\n", money(p.NowPerMonth), p.Days, money(p.CostPerMonth), total)
		}
	}
	if newNodes >= r.CostPerMonth*minPaceShare {
		fmt.Fprintf(b, "%s of it is for %s started in the last 24 hours, counted as if running all month. It costs less if they do not.\n", money(r.NewNodesPerMonth), count(r.NewNodes, "node"))
	}
}

// spotGuessText is spotGuessNote in the frontend's lib/costs.js.
func spotGuessText(b *strings.Builder, g *SpotGuess, money func(float64) string) {
	if g == nil {
		return
	}
	fmt.Fprintf(b, "It is likely between %s and %s: the market price of %s is not known. They count as %d%% of their on-demand price, and most types cost %d%% to %d%%.", money(g.LowPerMonth), money(g.HighPerMonth), count(g.Nodes, "Spot node"), g.SharePercent, g.LowPercent, g.HighPercent)
	if g.MarketOff {
		b.WriteString(" Set SPOT_MARKET_URL to count current prices.")
	}
	b.WriteString("\n")
}

// changeText compares the last days with the ones before.
func changeText(b *strings.Builder, h *CostHistory, money func(float64) string) {
	if h == nil || h.Before == nil || h.After == nil {
		b.WriteString("What changed is not known yet: it takes two whole days of history.\n")
		return
	}
	fmt.Fprintf(b, "From %s to %s it cost %s a month, against %s from %s to %s.", h.After.From, h.After.To, money(h.After.CostPerMonth), money(h.Before.CostPerMonth), h.Before.From, h.Before.To)
	if n := partDays(h); n > 0 {
		fmt.Fprintf(b, " Recorded only in part: %s, so the rate of the recorded hours stands for the rest.", count(n, "day"))
	}
	if moved := movedCost(h.Moves); moved > 0 && math.Abs(h.After.CostPerMonth-h.Before.CostPerMonth) < h.Before.CostPerMonth/100 && moved >= h.Before.CostPerMonth/20 {
		fmt.Fprintf(b, " The total stayed the same, but %s a month moved from one thing to another.", money(moved))
	}
	if len(h.Moves) == 0 {
		b.WriteString("\n")
		return
	}
	for _, kind := range lateKinds {
		if from := h.LeftOut[kind]; from != "" {
			fmt.Fprintf(b, " %s recorded since %s and left out of it.", map[string]string{costhistory.Balancers: "Load balancers are", costhistory.Internet: "Internet traffic is"}[kind], from)
		}
	}
	if text := priceText(h, money); text != "" {
		b.WriteString(" " + text + "What moved it most:\n")
	} else {
		b.WriteString(" What moved it most:\n")
	}
	for i, m := range h.Moves {
		if i == 5 {
			break
		}
		sign := "+"
		if m.Change < 0 {
			sign = "-"
		}
		fmt.Fprintf(b, "- %s: %s%s", moveName(m), sign, money(math.Abs(m.Change)))
		if unit := moveUnit(m.Kind); unit != "" {
			fmt.Fprintf(b, " (%.3g to %.3g %s on average)", m.UnitsBefore, m.UnitsAfter, unit)
		}
		b.WriteString("\n")
	}
}

// partDays counts the compared days that were not recorded whole.
func partDays(h *CostHistory) int {
	n := 0
	for _, d := range h.Days {
		if d.Hours < 23 && d.Day >= h.Before.From && d.Day <= h.After.To {
			n++
		}
	}
	return n
}

// movedCost is what went down in one place and up in another: the smaller of
// both sums, so it is never more than what the moves show.
func movedCost(moves []CostMove) float64 {
	var up, down float64
	for _, m := range moves {
		up += math.Max(m.Change, 0)
		down += math.Max(-m.Change, 0)
	}
	return math.Min(up, down)
}

func moveName(m CostMove) string {
	switch m.Kind {
	case costhistory.Free:
		return "free room, " + poolName(m.Name, "nodes without a NodePool")
	case costhistory.Volumes:
		return "volumes no pod uses, " + orText(m.Namespace, "no namespace")
	case costhistory.Balancers:
		return "load balancer, " + orText(m.Namespace, "no namespace") + "/" + m.Name
	case costhistory.Internet:
		return "internet traffic, " + orText(m.Namespace, "no namespace") + "/" + m.Name
	case costhistory.Workload:
		return orText(m.Namespace, "no namespace") + "/" + m.Name
	}
	return "nodes of unknown size"
}

func moveUnit(kind string) string {
	switch kind {
	case costhistory.Free:
		return "nodes"
	case costhistory.Volumes:
		return "volumes"
	case costhistory.Balancers:
		return "load balancers"
	case costhistory.Internet:
		return "GB a day"
	case costhistory.Workload:
		return "pods"
	}
	return ""
}

func isAreCount(n int, word string) string {
	return count(n, word) + " " + isAre(n)
}

func costsVerb(nodes int) string {
	if nodes == 1 {
		return "1 node costs"
	}
	return fmt.Sprintf("%d nodes cost", nodes)
}

// sharePercent never calls something nothing.
func sharePercent(part, whole float64) string {
	if part > 0 && part < whole/100 {
		return "<1%"
	}
	return percent(part, whole)
}

// poolText names the NodePool or, without Karpenter, the node group.
func poolText(p FreeRoom) string {
	if p.NodePool == "" && p.NodeGroup != "" {
		return "node group " + p.NodeGroup
	}
	return orText(p.NodePool, "nodes without a NodePool")
}
