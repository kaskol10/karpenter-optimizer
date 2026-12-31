package api

import (
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
)

// After a restart at night there is no GPU node, and the price is still known.
func TestRecordedGPUPrice(t *testing.T) {
	s := mcpTestServer(t)
	s.costHistory = nil
	if got := s.recordedGPUPrice(); got != 0 {
		t.Errorf("without a store = %v", got)
	}
	s.costHistory = costhistory.NewMemStore(costhistory.DefaultRetention)
	if got := s.recordedGPUPrice(); got != 0 {
		t.Errorf("nothing recorded = %v", got)
	}
	now := time.Now().UTC()
	with := &CostReport{GPU: &GPUCost{GPUs: 2, CostPerMonth: 2 * 3 * hoursPerMonth}}
	rows := costRows(with, now, 30*time.Minute)
	sum := 0.0
	for _, r := range rows {
		sum += r.Cost
	}
	if sum != 0 { // the GPU rows must never add to the cost
		t.Errorf("the GPUs were counted as a cost: %v", sum)
	}
	for _, r := range [][]costhistory.Row{rows, costRows(&CostReport{}, now, 10*time.Hour)} {
		if err := s.costHistory.Add(now, r); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.recordedGPUPrice(); !near(got, 3) {
		t.Errorf("price = %v, want 3", got)
	}

	read := func(h *gpuHistory) float64 {
		for range 200 {
			if _, perHour, loading, _ := h.get(time.Now()); !loading {
				return perHour
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("never read")
		return 0
	}
	reader := fakeGPUHours{hours: gpuWeek(3, 7, 6)}
	if got := read(&gpuHistory{reader: reader, recorded: s.recordedGPUPrice}); !near(got, 3) {
		t.Errorf("after a restart = %v", got)
	}
	now2 := &gpuHistory{reader: reader, recorded: s.recordedGPUPrice}
	now2.setPrice(&GPUCost{GPUs: 1, CostPerMonth: 5 * hoursPerMonth})
	if got := read(now2); !near(got, 5) {
		t.Errorf("nodes that run now have the price: %v", got)
	}

	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.gpuHistory = &gpuHistory{reader: reader}
	read(s.gpuHistory)
	r := s.allSavings(t.Context())
	if !strings.Contains(strings.Join(r.Missing, "|"), gpuPricePart) {
		t.Errorf("GPU hours without a price were dropped in silence: %+v", r.Missing)
	}
}

func TestWaitingText(t *testing.T) {
	waiting := []kubernetes.WaitingLLMPod{{Namespace: "llm", Name: "big"}, {Namespace: "llm", Name: "small", NoNode: true}}
	if got := waitingText(waiting, ""); !strings.Contains(got, "Waiting for a node: llm/small.") || !strings.Contains(got, "Being started on their node: llm/big.") {
		t.Errorf("text = %q", got)
	}
	if got := waitingText(waiting, "BIG"); strings.Contains(got, "small") || !strings.Contains(got, "llm/big") {
		t.Errorf("one model = %q", got)
	}
	if got := waitingText(nil, ""); got != "" {
		t.Errorf("none = %q", got)
	}
}
