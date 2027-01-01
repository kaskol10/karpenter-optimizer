package usage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// What kube-state-metrics said about a past day, every half hour, as often as
// costs are recorded. A pod counts while it has a node, also before it runs, and
// not once it is finished.
const (
	pastStep     = 30 * time.Minute
	pastStepText = "[1d:30m]"

	promPastStepsQuery   = `count_over_time((count(kube_node_info))` + pastStepText + `)`
	promPastNodesQuery   = `sum_over_time((max by (node) (kube_node_info))` + pastStepText + `)`
	promPastLabelsQuery  = `max by (node, %s) (last_over_time(kube_node_labels[1d]))`
	promPastSizeQuery    = `max by (node, resource) (last_over_time(kube_node_status_allocatable{resource=~"cpu|memory|nvidia_com_gpu"}[1d]))`
	promPastPodsQuery    = `sum_over_time((max by (namespace, pod, node, created_by_kind, created_by_name) (kube_pod_info{node!=""}))` + pastStepText + `)`
	promPastPhaseQuery   = `sum_over_time((max by (namespace, pod) (kube_pod_status_phase{phase=~"Pending|Running"}))` + pastStepText + `) > 0`
	promPastRequestQuery = `sum by (namespace, pod, resource) (max by (namespace, pod, container, resource) (last_over_time(kube_pod_container_resource_requests{resource=~"cpu|memory|nvidia_com_gpu|nvidia_com_gpumem"}[1d])))`

	// As promCPUQuery and promMemQuery, at every sixth of their steps: the
	// blocks of old days are slow to read for a small Prometheus.
	promPastCPUQuery = `quantile_over_time(0.95, (sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{container!="",container!="POD"}[5m])))` + pastStepText + `)`
	promPastMemQuery = `quantile_over_time(0.95, (sum by (namespace, pod) (container_memory_working_set_bytes{container!="",container!="POD"}))` + pastStepText + `)`
)

// PastNode is a node of a past day.
type PastNode struct {
	Name   string
	Labels map[string]string // those asked for, as Kubernetes writes them
	Share  float64           // of the readings of the day, from 0 to 1
	// What pods could have.
	CPUCores  float64
	MemoryGiB float64
	GPUs      float64
	// GPUBusy is the percentage of its time that its GPUs worked; nil without a
	// reading of them.
	GPUBusy *float64
}

// PastPod is a pod of a past day, on one node.
type PastPod struct {
	Namespace string
	Name      string
	Node      string
	OwnerKind string // empty without one
	OwnerName string
	Share     float64 // of the readings of the day in which it was there
	// What it requested.
	CPUCores  float64
	MemoryGiB float64
	GPUs      float64
	GPUMemMiB float64   // HAMi
	Use       *PodUsage // the p95 of the day; nil without a reading
}

// PastDay is the nodes and pods of a day that is over.
type PastDay struct {
	Hours float64 // with readings; 0 when Prometheus does not go back that far
	Nodes []PastNode
	Pods  []PastPod
}

// PastDay reads the day (UTC) that ended at end, with these labels of its nodes.
// It needs kube-state-metrics, and its kube_node_labels for the labels.
func (p *Prometheus) PastDay(ctx context.Context, end time.Time, labels []string) (*PastDay, error) {
	slow := *p
	client := *p.Client
	client.Timeout = queryTimeout
	// A second earlier, so that midnight is a reading of the next day only.
	slow.Client, slow.at = &client, end.Add(-time.Second)
	p = &slow

	day := &PastDay{}
	steps, err := p.query(ctx, promPastStepsQuery)
	if err != nil || len(steps) == 0 || steps[0].Value <= 0 {
		return day, err
	}
	all := steps[0].Value
	day.Hours = min(all*pastStep.Hours(), 24)

	// One after the other, to go easy on Prometheus.
	names := make([]string, len(labels))
	for i, l := range labels {
		names[i] = metricLabel(l)
	}
	results := map[string][]promSample{}
	for _, q := range []string{promPastNodesQuery, fmt.Sprintf(promPastLabelsQuery, strings.Join(names, ", ")), promPastSizeQuery, promPastPodsQuery, promPastPhaseQuery, promPastRequestQuery, promPastCPUQuery, promPastMemQuery, promGPUBusyQuery} {
		if results[q], err = p.query(ctx, q); err != nil {
			return nil, err
		}
	}

	nodes := map[string]*PastNode{}
	for _, s := range results[promPastNodesQuery] {
		nodes[s.Metric["node"]] = &PastNode{Name: s.Metric["node"], Labels: map[string]string{}, Share: min(s.Value/all, 1)}
	}
	for _, s := range results[fmt.Sprintf(promPastLabelsQuery, strings.Join(names, ", "))] {
		if n := nodes[s.Metric["node"]]; n != nil {
			for i, l := range labels {
				if v := s.Metric[names[i]]; v != "" {
					n.Labels[l] = v
				}
			}
		}
	}
	for _, s := range results[promPastSizeQuery] {
		if n := nodes[s.Metric["node"]]; n != nil {
			setResource(s, &n.CPUCores, &n.MemoryGiB, &n.GPUs, nil)
		}
	}
	for _, s := range results[promGPUBusyQuery] {
		if n := nodes[s.Metric["Hostname"]]; n != nil {
			busy := s.Value
			n.GPUBusy = &busy
		}
	}
	for _, n := range nodes {
		day.Nodes = append(day.Nodes, *n)
	}

	requests, used := map[string]*PastPod{}, map[string]*PodUsage{}
	for _, s := range results[promPastRequestQuery] {
		key := podKeyFromLabels(s.Metric)
		if requests[key] == nil {
			requests[key] = &PastPod{}
		}
		r := requests[key]
		setResource(s, &r.CPUCores, &r.MemoryGiB, &r.GPUs, &r.GPUMemMiB)
	}
	for _, s := range results[promPastCPUQuery] {
		used[podKeyFromLabels(s.Metric)] = &PodUsage{CPUCores: s.Value}
	}
	for _, s := range results[promPastMemQuery] {
		key := podKeyFromLabels(s.Metric)
		if used[key] == nil {
			used[key] = &PodUsage{}
		}
		used[key].MemoryGiB = s.Value / (1 << 30)
	}
	unfinished := map[string]float64{}
	for _, s := range results[promPastPhaseQuery] {
		unfinished[podKeyFromLabels(s.Metric)] = s.Value
	}
	for _, s := range results[promPastPodsQuery] {
		key := podKeyFromLabels(s.Metric)
		if key == "" || unfinished[key] <= 0 {
			continue
		}
		pod := PastPod{}
		if r := requests[key]; r != nil {
			pod = *r
		}
		pod.Namespace, pod.Name, pod.Node = s.Metric["namespace"], s.Metric["pod"], s.Metric["node"]
		pod.Share, pod.Use = min(s.Value/all, unfinished[key]/all, 1), used[key]
		if kind := s.Metric["created_by_kind"]; kind != "<none>" { // how kube-state-metrics writes it
			pod.OwnerKind, pod.OwnerName = kind, s.Metric["created_by_name"]
		}
		day.Pods = append(day.Pods, pod)
	}
	return day, nil
}

// setResource puts a value where its resource label says.
func setResource(s promSample, cpu, memory, gpus, gpuMem *float64) {
	switch s.Metric["resource"] {
	case "cpu":
		*cpu = s.Value
	case "memory":
		*memory = s.Value / (1 << 30)
	case "nvidia_com_gpu":
		*gpus = s.Value
	case "nvidia_com_gpumem":
		if gpuMem != nil {
			*gpuMem = s.Value
		}
	}
}

// metricLabel is how kube-state-metrics writes the name of a label.
func metricLabel(label string) string {
	return "label_" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, label)
}
