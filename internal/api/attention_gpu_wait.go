package api

import (
	"fmt"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	// Out of the last 7 days: GPU nodes that ran at an hour of the day on no
	// more than rareGPUDays do not usually run then, on usualGPUDays they do.
	rareGPUDays  = 2
	usualGPUDays = 5
	// gpuStartGrace is how long a GPU node may take to come after the hour
	// changed: machines of that kind start slowly.
	gpuStartGrace = 30 * time.Minute
)

// gpuSchedule is whether GPU nodes usually run at an hour, from the last days.
type gpuSchedule struct {
	expected bool // they usually do not run now
	unusual  bool // they usually do, and have had time to start
	text     string
}

// gpuNodeSchedule is nil when it says nothing: a GPU node runs, or GPUs ran on
// too few days to know.
func gpuNodeSchedule(in attentionInput) *gpuSchedule {
	if len(in.nodes) == 0 { // they could not be read
		return nil
	}
	for _, n := range in.nodes {
		if n.GPUCapacity > 0 {
			return nil
		}
	}
	var days [24]int
	seen, ran := map[string]bool{}, map[int64]bool{}
	for _, h := range in.gpuHours {
		if h.GPUs < 0.5 {
			continue
		}
		at := h.At.UTC()
		days[at.Hour()]++
		seen[at.Format(time.DateOnly)] = true
		ran[at.Unix()] = true
	}
	if len(seen) < usualGPUDays {
		return nil
	}
	now := in.now.UTC()
	hour, before := now.Hour(), now.Add(-gpuStartGrace)
	g := &gpuSchedule{
		// Around a start or a stop, the hour before counts too.
		expected: days[hour] <= rareGPUDays || days[before.Hour()] <= rareGPUDays,
		unusual:  days[hour] >= usualGPUDays && days[before.Hour()] >= usualGPUDays,
		text:     fmt.Sprintf("GPU nodes ran at this hour (%02d:00 UTC) on %d of the last %d days.", hour, days[hour], usage.GPUHourDays),
	}
	if day := now.Weekday(); (day == time.Saturday || day == time.Sunday) && !ran[now.Truncate(time.Hour).AddDate(0, 0, -usage.GPUHourDays).Unix()] {
		g.expected, g.unusual = true, false
		g.text = fmt.Sprintf("GPU nodes did not run at this hour (%02d:00 UTC) last %s either.", hour, day)
	}
	if g.expected {
		for i := 1; i < 24; i++ {
			if next := (hour + i) % 24; days[next] >= usualGPUDays && days[(next+23)%24] < usualGPUDays {
				g.text += fmt.Sprintf(" On most days they are there from %02d:00 UTC.", next)
				break
			}
		}
	}
	return g
}

// waitsForGPU is a pod that no node takes and that asks for a GPU.
func waitsForGPU(p kubernetes.PendingPod) bool { return p.NodeName == "" && p.GPU }

// gpuWaitItem words the pods that wait for a GPU node while there is none. GPU
// nodes that stop at night on purpose must not look like a failure, and one
// that did not come in the morning must not look like the night.
func gpuWaitItem(item *AttentionItem, pods int, g *gpuSchedule) {
	// The hours first: a phone only shows the first lines.
	names := item.Evidence
	item.Evidence = []string{g.text}
	switch {
	case g.expected:
		item.Severity = severityInfo
		item.Title = fmt.Sprintf("%s for a GPU node, as usual at this hour", waitText(pods))
	case g.unusual:
		item.Title = fmt.Sprintf("%s for a GPU node, and there usually is one at this hour", waitText(pods))
		item.Evidence = append(item.Evidence, "Look at what starts it: a schedule, the autoscaler, or a provider that has none of that type left.")
	default:
		item.Title = fmt.Sprintf("%s for a GPU node", waitText(pods))
	}
	item.Evidence = append(item.Evidence, names...)
}

func waitText(pods int) string {
	if pods == 1 {
		return "1 pod waits"
	}
	return fmt.Sprintf("%d pods wait", pods)
}

// gpuWaiters counts the pods that wait for a GPU node while there is none.
func gpuWaiters(in attentionInput) int {
	if len(in.nodes) == 0 {
		return 0
	}
	for _, n := range in.nodes {
		if n.GPUCapacity > 0 {
			return 0
		}
	}
	n := 0
	for _, p := range in.pending {
		if waitsForGPU(p) {
			n++
		}
	}
	return n
}
