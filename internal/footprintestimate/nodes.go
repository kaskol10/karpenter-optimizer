package footprintestimate

import (
	"context"
	"fmt"
	"time"

	"github.com/karpenter-optimizer/internal/gatewaydash"
)

// Querier runs a PromQL instant query at a moment (*gatewaydash.Prom).
type Querier interface {
	Query(ctx context.Context, q string, at time.Time) ([]gatewaydash.Sample, error)
}

// The queries, evaluated at the end of the day. kube_node_* come from
// kube-state-metrics, node_* from node-exporter and DCGM_* from NVIDIA's
// exporter (optional).
const (
	// Evaluated one hour into the day: empty when Prometheus does not hold
	// the day's start.
	startQuery = `count(count_over_time(kube_node_info[1h]))`
	// Samples on a 5-minute grid: 12 are an hour.
	hoursQuery = `max by (node) (count_over_time(kube_node_info[1d:5m])) / 12`
	typesQuery = `max by (node, label_node_kubernetes_io_instance_type, label_topology_kubernetes_io_region) (last_over_time(kube_node_labels{label_node_kubernetes_io_instance_type!=""}[1d]))`
	// The exporter's pod is part of the key because a node that replaces
	// another can get its address on the same day.
	namesQuery = `max by (instance, pod, nodename) (last_over_time(node_uname_info[1d]))`
	idleQuery  = `sum by (instance, pod) (increase(node_cpu_seconds_total{mode=~"idle|iowait|steal"}[1d]))`
	cpuQuery   = `sum by (instance, pod) (increase(node_cpu_seconds_total[1d]))`
	// Per card first: a restarted exporter leaves two series for one card.
	gpuQuery      = `sum by (Hostname) (max by (Hostname, UUID) (avg_over_time(DCGM_FI_DEV_POWER_USAGE[1d])))`
	gpuHoursQuery = `max by (Hostname) (count_over_time((max by (Hostname) (DCGM_FI_DEV_POWER_USAGE))[1d:5m])) / 12`
)

// minGPUCoverage is the part of a node's hours its GPU power must have been
// measured for the average to stand for the day.
const minGPUCoverage = 0.5

// PrometheusNodes is a NodeSource.
type PrometheusNodes struct {
	Prometheus Querier
	// Live returns the type and region of the nodes there are now, for
	// clusters whose kube-state-metrics does not export node labels. nil =
	// none.
	Live func(ctx context.Context) (map[string]NodeType, error)
}

// NodeType is what a node's labels say it is.
type NodeType struct{ InstanceType, Region string }

func (p *PrometheusNodes) Day(ctx context.Context, day time.Time) ([]NodeDay, bool, error) {
	start := day.UTC().Truncate(24 * time.Hour)
	end := start.Add(24 * time.Hour)
	held, err := p.Prometheus.Query(ctx, startQuery, start.Add(time.Hour))
	if err != nil {
		return nil, false, err
	}
	if len(held) == 0 {
		return nil, false, nil
	}
	results := map[string][]gatewaydash.Sample{}
	for _, q := range []string{hoursQuery, typesQuery, namesQuery, idleQuery, cpuQuery, gpuQuery, gpuHoursQuery} {
		if results[q], err = p.Prometheus.Query(ctx, q, end); err != nil {
			return nil, false, fmt.Errorf("nodes of %s: %w", start.Format(DayLayout), err)
		}
	}

	types := map[string]NodeType{}
	if p.Live != nil {
		// Best effort: the labels in Prometheus are the main source.
		if live, err := p.Live(ctx); err == nil {
			for name, t := range live {
				types[name] = t
			}
		}
	}
	for _, s := range results[typesQuery] {
		types[s.Metric["node"]] = NodeType{
			InstanceType: s.Metric["label_node_kubernetes_io_instance_type"],
			Region:       s.Metric["label_topology_kubernetes_io_region"],
		}
	}

	type exporter struct{ instance, pod string }
	of := func(s gatewaydash.Sample) exporter { return exporter{s.Metric["instance"], s.Metric["pod"]} }
	nodeOf := map[exporter]string{}
	for _, s := range results[namesQuery] {
		nodeOf[of(s)] = s.Metric["nodename"]
	}
	idle, total := map[string]float64{}, map[string]float64{}
	for _, s := range results[idleQuery] {
		idle[nodeOf[of(s)]] += s.Value
	}
	for _, s := range results[cpuQuery] {
		total[nodeOf[of(s)]] += s.Value
	}
	gpu, gpuHours := map[string]float64{}, map[string]float64{}
	for _, s := range results[gpuQuery] {
		gpu[s.Metric["Hostname"]] = s.Value
	}
	for _, s := range results[gpuHoursQuery] {
		gpuHours[s.Metric["Hostname"]] = s.Value
	}

	out := make([]NodeDay, 0, len(results[hoursQuery]))
	for _, s := range results[hoursQuery] {
		name := s.Metric["node"]
		if name == "" {
			continue
		}
		n := NodeDay{Name: name, InstanceType: types[name].InstanceType, Region: types[name].Region, Hours: min(s.Value, 24)}
		if t := total[name]; t > 0 {
			load := 1 - idle[name]/t
			n.CPULoad = &load
		}
		if w, ok := gpu[name]; ok && gpuHours[name] >= n.Hours*minGPUCoverage {
			n.GPUWatts = &w
		}
		out = append(out, n)
	}
	return out, true, nil
}
