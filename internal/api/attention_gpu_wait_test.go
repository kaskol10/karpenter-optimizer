package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/litellm"
)

// gpuWeek starts on Monday 2030-01-07; GPU nodes run from 03:00 to 19:00 UTC.
func TestGPUWait(t *testing.T) {
	at := func(day, hour, minute int) attentionInput {
		now := time.Date(2030, 1, day, hour, minute, 0, 0, time.UTC)
		since := now.Add(-time.Hour)
		return attentionInput{
			now: now, nodes: []kubernetes.NodeInfo{{Name: "cpu-1"}}, gpuHours: gpuWeek(3, 19, 9),
			pending: []kubernetes.PendingPod{
				{Namespace: "llm", Name: "big", Reason: "Unschedulable", Message: "0/1 nodes", Since: since, GPU: true},
				{Namespace: "llm", Name: "small", Reason: "Unschedulable", Message: "0/1 nodes", Since: since, GPU: true},
				{Namespace: "shop", Name: "web", Reason: "Unschedulable", Message: "0/1 nodes", Since: since},
			},
		}
	}
	gpu := func(in attentionInput) AttentionItem {
		t.Helper()
		for _, item := range buildAttention(in) {
			if strings.HasSuffix(item.ID, "/NoGPUNode") {
				return item
			}
		}
		return AttentionItem{}
	}

	night := buildAttention(at(14, 21, 0))
	if len(night) != 2 || night[0].Title != "No node takes 1 pod" || night[0].Severity != severityWarning {
		t.Fatalf("the pod without a GPU is still a warning, and first: %+v", night)
	}
	if x := night[1]; x.Severity != severityInfo || x.Title != "2 pods wait for a GPU node, as usual at this hour" ||
		strings.Join(x.Evidence, "|") != "GPU nodes ran at this hour (21:00 UTC) on 0 of the last 7 days. On most days they are there from 03:00 UTC.|llm/big, llm/small." {
		t.Errorf("night = %+v", x)
	}
	if x := gpu(at(14, 3, 10)); x.Severity != severityInfo {
		t.Errorf("it needs some minutes to start: %+v", x)
	}
	if x := gpu(at(14, 9, 0)); x.Severity != severityWarning || x.Title != "2 pods wait for a GPU node, and there usually is one at this hour" || !strings.Contains(x.Evidence[0], "on 7 of the last 7 days") {
		t.Errorf("morning = %+v", x)
	}

	some := at(14, 18, 45) // that hour only on three days
	some.gpuHours = append(gpuWeek(3, 18, 9), gpuWeek(18, 19)[:3]...)
	if x := gpu(some); x.Severity != severityWarning || x.Title != "2 pods wait for a GPU node" {
		t.Errorf("neither = %+v", x)
	}

	saturday := at(19, 9, 0)
	saturday.gpuHours = nil
	for _, h := range gpuWeek(3, 19, 9) {
		if h.At.Weekday() != time.Saturday {
			saturday.gpuHours = append(saturday.gpuHours, h)
		}
	}
	if x := gpu(saturday); x.Severity != severityInfo || !strings.Contains(x.Evidence[0], "last Saturday either") {
		t.Errorf("saturday = %+v", x)
	}

	few := at(14, 21, 0)
	few.gpuHours = few.gpuHours[:3*16]
	runs := at(14, 21, 0)
	runs.nodes[0].GPUCapacity = 1
	unread := at(14, 21, 0)
	unread.nodes = nil
	for name, in := range map[string]attentionInput{"three days say nothing": few, "a GPU node is there": runs, "nodes unknown": unread} {
		if x := gpu(in); x.ID != "" {
			t.Errorf("%s: %+v", name, x)
		}
	}
	if gpuWaiters(runs) != 0 || gpuWaiters(unread) != 0 {
		t.Error("nobody waits for a GPU node that is there, or that is not known")
	}

	rate := 100.0
	failing := at(14, 21, 0)
	failing.gateway = &litellm.GatewayHealth{Online: true, Recent: &litellm.RecentTraffic{Minutes: 60, FailedRequests: 50, TotalRequests: 50, ErrorRatePct: &rate}}
	if items := gatewayItems(failing); len(items) != 1 || !strings.Contains(strings.Join(items[0].Evidence, " "), "no GPU node now and 2 pods wait for one") {
		t.Errorf("gateway = %+v", items)
	}
}
