package api

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

func TestUnaskedSavings(t *testing.T) {
	t.Parallel()
	quiet := usage.ModelTokens{Namespace: "llm", Model: "speech", Days: 5, ReplicaHours: 90, Counted: true, Pods: []string{"speech-6f8-a", "speech-7c9-b"}}
	with := func(change func(*usage.ModelTokens)) []usage.ModelTokens {
		m := quiet
		change(&m)
		return []usage.ModelTokens{m}
	}
	same := func(*usage.ModelTokens) {}
	now := &CostReport{Namespaces: []NamespaceCost{
		{Name: "shop", Workloads: []WorkloadCost{{Name: "speech", CostSplit: CostSplit{CostPerMonth: 9}}}},
		{Name: "llm", Workloads: []WorkloadCost{{Name: "speech", CostSplit: CostSplit{CostPerMonth: 500}, Keeps: &NodesToSpare{Nodes: 1}}}},
	}}
	night := &CostReport{Recorded: &CostPeriod{Holders: []CostHolder{
		{Kind: "free", CostPerMonth: 70}, {Kind: "workload", Namespace: "llm", Name: "speech", CostPerMonth: 200}, {Kind: "workload", Namespace: "llm", Name: "speech-big", CostPerMonth: 900},
	}}}
	servers := []string{"llm/speech-7c9-c"}
	for name, c := range map[string]struct {
		models  []usage.ModelTokens
		servers []string
		costs   *CostReport
		month   float64 // 0: no saving
		says    string
	}{
		"running":                 {with(same), servers, now, 500, "Without it 1 node could go today."},
		"waits for a node":        {with(same), servers, night, 200, "on the last recorded days. The nodes cost the same without it"},
		"asked once":              {with(func(m *usage.ModelTokens) { m.Requests = 1 }), servers, now, 0, ""},
		"tokens but no request":   {with(func(m *usage.ModelTokens) { m.OutputTokens = 5 }), servers, now, 0, ""},
		"requests not counted":    {with(func(m *usage.ModelTokens) { m.Counted = false }), servers, now, 0, ""},
		"new":                     {with(func(m *usage.ModelTokens) { m.Days = 2 }), servers, now, 0, ""},
		"hardly ran":              {with(func(m *usage.ModelTokens) { m.ReplicaHours = 3 }), servers, now, 0, ""},
		"stopped since":           {with(same), nil, now, 0, ""},
		"only another one is now": {with(same), []string{"llm/speech-big-5d-a"}, night, 0, ""},
		"no price":                {with(same), servers, &CostReport{}, 0, ""},
	} {
		got := unaskedSavings(c.models, c.servers, c.costs, "$")
		if c.month == 0 {
			if len(got) != 0 {
				t.Errorf("%s: %+v", name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].PerMonth != c.month || !got[0].UpTo || got[0].Kind != "unasked-model" {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		if mind := strings.Join(got[0].Mind, " "); !strings.Contains(mind, c.says) || !strings.Contains(mind, "ran 90 hours in all, on 5 of those days") {
			t.Errorf("%s says %q", name, mind)
		}
	}
	if got := listSavings(savingsInput{models: with(same), servers: servers, costs: now, symbol: "$"}); len(got) != 1 || got[0].Title != "Nobody asked the model speech anything in 7 days" {
		t.Errorf("in the list: %+v", got)
	}
}

// Prometheus is only asked in a cluster with model servers, also when they wait.
func TestUnaskedPending(t *testing.T) {
	t.Parallel()
	pod := func(name string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "llm", Name: name},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Image: "example/vllm:1"}}},
			Status:     corev1.PodStatus{Phase: phase, PodIP: "10.0.0.1"},
		}
	}
	all := func(h *modelTokenHistory, pods ...*corev1.Pod) *AllSavings {
		c := fake.NewClientset()
		for _, p := range pods {
			_, _ = c.CoreV1().Pods("llm").Create(context.Background(), p, metav1.CreateOptions{})
		}
		s := &Server{config: &config.Config{}, usage: usage.NewCollector(time.Minute), k8sClient: kubernetes.NewClientWithClientset(c), modelTokens: h}
		return s.allSavings(context.Background())
	}
	loading := func() *modelTokenHistory { return &modelTokenHistory{running: true} }
	if r := all(loading()); slices.Contains(r.Pending, unaskedPart) || slices.Contains(r.Missing, unaskedPart) {
		t.Errorf("without model servers: %q, %q", r.Pending, r.Missing)
	}
	if r := all(loading(), pod("a", corev1.PodRunning), pod("b", corev1.PodPending)); !slices.Contains(r.Pending, unaskedPart) {
		t.Errorf("while reading: %q", r.Pending)
	}
	if r := all(nil, pod("b", corev1.PodPending)); !slices.Contains(r.Missing, unaskedPart) {
		t.Errorf("without Prometheus: %q", r.Missing)
	}
}
