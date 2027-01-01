package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	// costFillDays is how far back a new history is filled, when Prometheus
	// goes back that far.
	costFillDays = 30
	// costFillRecent is how young a history has to be: in an older one the
	// prices of today next to those recorded would look like a change.
	costFillRecent = 3
	costFillWait   = 5 * time.Minute  // after a start, and after a failure
	costFillTries  = 12               // failures in all
	costFillPause  = 20 * time.Second // between days, to go easy on Prometheus
)

// pastReader is the days that a Prometheus with kube-state-metrics still has.
type pastReader interface {
	PastDay(ctx context.Context, end time.Time, labels []string) (*usage.PastDay, error)
}

// startCostFill works out the days before a new history from what Prometheus
// kept, so that it does not start empty. Until ctx ends, or there is no more.
func (s *Server) startCostFill(ctx context.Context) {
	if s.k8sClient == nil || s.costHistory == nil || s.config == nil || s.config.PrometheusURL == "" || !s.config.CostHistoryFill {
		return
	}
	prom := usage.NewPrometheus(s.config.PrometheusURL)
	prom.Tenant = s.config.PrometheusTenant
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(costFillWait):
		}
		err := retry(ctx, costFillTries, costFillWait, func() error {
			err := s.fillCosts(ctx, prom, s.instancePricer(ctx), time.Now(), costFillPause)
			if err != nil && ctx.Err() == nil {
				log.Printf("cost history: a day before it could not be filled from Prometheus: %v", err)
			}
			return err
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("cost history: gave up filling the days before it after %d tries", costFillTries)
		}
	}()
}

// fillCosts fills the days that the history has nothing of, the newest first.
func (s *Server) fillCosts(ctx context.Context, prom pastReader, price nodePrice, now time.Time, pause time.Duration) error {
	if price == nil {
		return errors.New("there are no prices")
	}
	today := now.UTC().Truncate(24 * time.Hour)
	days := min(costFillDays, s.costRetention.Days()-1)
	rows, err := s.costHistory.Rows(today.AddDate(0, 0, -costHistoryDays).Format(costhistory.DayLayout), today.Format(costhistory.DayLayout))
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, r := range rows {
		have[r.Day] = true
	}
	if first := firstRecorded(rows); first != "" && first < today.AddDate(0, 0, -costFillRecent).Format(costhistory.DayLayout) {
		return nil
	}
	filled, skipped, unpriced := 0, 0, 0
	for back := 1; back <= days; back++ {
		day := today.AddDate(0, 0, -back)
		name := day.Format(costhistory.DayLayout)
		if have[name] {
			continue
		}
		past, err := prom.PastDay(ctx, day.AddDate(0, 0, 1), kubernetes.NodeLabels)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if past.Hours <= 0 {
			break // Prometheus does not go back that far
		}
		if past.Hours < minRecordedHours { // its oldest day is seldom whole
			skipped++
			continue
		}
		report, pools, err := s.pastCosts(ctx, past, price, day)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if report.UnpricedNodes > 0 {
			unpriced++
		}
		done, err := s.costHistory.Fill(name, pastRows(report, past, pools, day))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if done {
			filled++
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	if filled > 0 {
		log.Printf("cost history: %s before it filled from Prometheus at today's prices, %d left out with too few hours, %d with nodes without a price", count(filled, "day"), skipped, unpriced)
	}
	return nil
}

// firstRecorded is the oldest day that was recorded and not filled.
func firstRecorded(rows []costhistory.Row) string {
	filled := map[string]bool{}
	for _, r := range rows {
		if r.Kind == costhistory.Filled {
			filled[r.Day] = true
		}
	}
	first := ""
	for _, r := range rows {
		if !filled[r.Day] && (first == "" || r.Day < first) {
			first = r.Day
		}
	}
	return first
}

// pastCosts is the report of a past day: its nodes and pods, at today's prices,
// and the volumes and load balancers of today that were there. It says the
// NodePool of each node too.
func (s *Server) pastCosts(ctx context.Context, past *usage.PastDay, price nodePrice, day time.Time) (*CostReport, map[string]string, error) {
	live, err := s.buildTopologyNodes(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	nodes, unknown := pastNodes(past, live)
	if unknown > 0 {
		return nil, nil, fmt.Errorf("the instance type of %s is not known: kube-state-metrics has to keep the labels of nodes (--metric-labels-allowlist=nodes=[*])", count(unknown, "node"))
	}
	attachTopologyCost(nodes, price)
	share := map[string]float64{}
	for _, n := range past.Nodes {
		share[n.Name] = n.Share
	}
	pools := map[string]string{}
	for i := range nodes { // one that was there for an hour costs an hour
		n := &nodes[i]
		pools[n.Name] = n.NodePool
		if n.CostPerHour != nil {
			cost := *n.CostPerHour * share[n.Name]
			n.CostPerHour = &cost
		}
	}

	storage, err := s.storageReport(ctx)
	if err != nil {
		return nil, nil, err
	}
	if storage.PricesLoading {
		return nil, nil, errors.New("the prices of volumes are still loading")
	}
	balancers, prices, _, err := s.loadBalancers(ctx)
	if err != nil {
		return nil, nil, err
	}
	r := buildCosts(nodes, pastStorage(storage, day))
	if r.NodesPerMonth <= 0 {
		return nil, nil, errors.New("no node has a price")
	}
	var there []kubernetes.LoadBalancer
	for _, b := range balancers {
		if wasThere(b.CreatedAt, day) {
			there = append(there, b)
		}
	}
	addLoadBalancers(r, there, prices)
	return r, pools, nil
}

// wasThere is whether something of that age was there for most of the day.
func wasThere(created, day time.Time) bool { return created.Before(day.Add(12 * time.Hour)) }

func pastStorage(now *StorageReport, day time.Time) *StorageReport {
	past := &StorageReport{}
	for _, v := range now.Volumes {
		if !wasThere(v.CreatedAt, day) {
			continue
		}
		past.Volumes = append(past.Volumes, v)
		if v.CostPerMonth == nil {
			past.Summary.Unpriced++
		} else {
			past.Summary.CostPerMonth += *v.CostPerMonth
		}
	}
	return past
}

// pastNodes is the nodes of a day with their pods. What a pod held counts for
// the part of the time of its node that it was there. live is for the nodes
// that are still here, when the metrics do not have their labels; unknown is
// how many have no instance type.
func pastNodes(past *usage.PastDay, live []TopologyNode) (nodes []TopologyNode, unknown int) {
	here := map[string]*TopologyNode{}
	for i := range live {
		here[live[i].Name] = &live[i]
	}
	at := map[string]int{}
	for _, p := range past.Nodes {
		info := kubernetes.NodeFromLabels(p.Name, p.Labels)
		n := TopologyNode{
			Name: p.Name, NodePool: info.NodePool, NodeGroup: info.NodeGroup, InstanceType: info.InstanceType, CapacityType: info.CapacityType,
			GPUCapacity: info.GPUCapacity, GPUMemTotalMiB: info.GPUMemTotalMiB,
			CPUUsage: &kubernetes.NodeUsage{Allocatable: p.CPUCores}, MemoryUsage: &kubernetes.NodeUsage{Allocatable: p.MemoryGiB},
		}
		if l := here[p.Name]; l != nil && n.InstanceType == "" {
			n.NodePool, n.NodeGroup, n.InstanceType, n.CapacityType = l.NodePool, l.NodeGroup, l.InstanceType, l.CapacityType
			n.GPUCapacity, n.GPUMemTotalMiB = l.GPUCapacity, l.GPUMemTotalMiB
		}
		if n.GPUCapacity == 0 {
			n.GPUCapacity = p.GPUs
		}
		if n.GPUCapacity > 0 {
			n.GPUBusyPercent = p.GPUBusy
		}
		if n.InstanceType == "" {
			unknown++
		}
		at[p.Name] = len(nodes)
		nodes = append(nodes, n)
	}
	for _, p := range past.Pods {
		i, ok := at[p.Node]
		if !ok || past.Nodes[i].Share <= 0 {
			continue
		}
		part := min(p.Share/past.Nodes[i].Share, 1)
		pod := TopologyPod{Name: p.Name, Namespace: p.Namespace, NodeName: p.Node, Requests: TopologyPodResources{
			CPUCores: p.CPUCores * part, MemoryGiB: p.MemoryGiB * part, GPU: p.GPUs * part, GPUMemMiB: p.GPUMemMiB * part,
		}}
		if p.Use != nil {
			pod.Usage = &usage.PodUsage{CPUCores: p.Use.CPUCores * part, MemoryGiB: p.Use.MemoryGiB * part}
		}
		pod.WorkloadName, pod.WorkloadType = kubernetes.WorkloadOf(p.Name, p.OwnerKind, p.OwnerName)
		nodes[i].Pods = append(nodes[i].Pods, pod)
	}
	return nodes, unknown
}

// pastRows is costRows for a past day, with the pods and nodes counted for the
// time they were there. Prices are left out: they are those of today, and not
// known for that day. pools is the NodePool of each node.
func pastRows(r *CostReport, past *usage.PastDay, pools map[string]string, day time.Time) []costhistory.Row {
	pods, nodes := map[[2]string]float64{}, map[string]float64{}
	for _, p := range past.Pods {
		name, _ := kubernetes.WorkloadOf(p.Name, p.OwnerKind, p.OwnerName)
		pods[[2]string{p.Namespace, name}] += p.Share
	}
	for _, n := range past.Nodes {
		nodes[pools[n.Name]] += n.Share
	}
	name := day.Format(costhistory.DayLayout)
	rows := []costhistory.Row{{Day: name, Kind: costhistory.Filled, Units: past.Hours}}
	for _, row := range costRows(r, day, time.Duration(past.Hours*float64(time.Hour))) {
		switch row.Kind {
		case costhistory.Price, costhistory.Priced, costhistory.GPU:
			continue
		case costhistory.Workload:
			row.Units = pods[[2]string{row.Namespace, row.Name}] * past.Hours
		case costhistory.Free:
			row.Units = nodes[row.Name] * past.Hours
		}
		rows = append(rows, row)
	}
	return rows
}
