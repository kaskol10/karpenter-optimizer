package usage

import (
	"context"
	"fmt"
	"time"
)

// Usage of each container over one day, sampled every 5 or 10 minutes. Memory
// is the highest reading and not a percentile: a request below it puts the pod
// first in line when the node runs out. A day at a time, because a week in one
// query is more than a small Prometheus can do.
const (
	promContainerCPUQuery = `quantile_over_time(0.95, (sum by (namespace, pod, container) (rate(container_cpu_usage_seconds_total{container!="",container!="POD"}[10m])))[%ds:10m])`
	promContainerMemQuery = `max_over_time((max by (namespace, pod, container) (container_memory_working_set_bytes{container!="",container!="POD"}))[%ds:5m])`

	// How much of the day Prometheus has: its oldest day is seldom whole.
	promCoverageQuery = `count_over_time((count(up))[%ds:10m]) / 144`

	containerDayTimeout = time.Minute
)

// ContainerDay is what every container used in one day (UTC), keyed
// "namespace/pod/container": CPU as the p95, memory as the highest.
type ContainerDay struct {
	Containers map[string]PodUsage
	// Coverage is the part of the day with readings, from 0 to 1.
	Coverage float64
}

// ContainerDay reads the part of a day before end, a day at most. It has no
// containers when Prometheus does not go back that far.
func (p *Prometheus) ContainerDay(ctx context.Context, end time.Time, part time.Duration) (*ContainerDay, error) {
	slow := *p
	client := *p.Client
	client.Timeout = containerDayTimeout
	slow.Client, slow.at = &client, end
	// Shorter than a step there may be no reading at all.
	seconds := int(max(part, 10*time.Minute).Seconds())
	// One after the other, to go easy on Prometheus.
	cpu, err := slow.query(ctx, fmt.Sprintf(promContainerCPUQuery, seconds))
	if err != nil {
		return nil, err
	}
	mem, err := slow.query(ctx, fmt.Sprintf(promContainerMemQuery, seconds))
	if err != nil {
		return nil, err
	}
	coverage, err := slow.query(ctx, fmt.Sprintf(promCoverageQuery, seconds))
	if err != nil {
		return nil, err
	}
	cores := make(map[string]float64, len(cpu))
	for _, s := range cpu {
		cores[containerKey(s.Metric)] = s.Value
	}
	out := make(map[string]PodUsage, len(mem))
	for _, s := range mem {
		key := containerKey(s.Metric)
		// Without both there is nothing to size.
		if c, ok := cores[key]; ok && podKeyFromLabels(s.Metric) != "" {
			out[key] = PodUsage{CPUCores: c, MemoryGiB: s.Value / (1 << 30)}
		}
	}
	day := &ContainerDay{Containers: out}
	if len(coverage) > 0 {
		day.Coverage = min(coverage[0].Value, 1)
	}
	return day, nil
}

func containerKey(m map[string]string) string {
	return m["namespace"] + "/" + m["pod"] + "/" + m["container"]
}
