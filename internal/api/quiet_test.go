package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

type fakeTraffic struct {
	pods map[string][]float64
	err  error
}

func (f *fakeTraffic) Traffic(context.Context) (map[string][]float64, error) { return f.pods, f.err }

func TestTrafficHistory(t *testing.T) {
	if pods, loading, err := (*trafficHistory)(nil).get(time.Now()); pods != nil || loading || err != nil {
		t.Error("without Prometheus something is known or loading")
	}
	f := &fakeTraffic{err: errors.New("no answer")}
	h := &trafficHistory{reader: f, running: true}
	if _, loading, _ := h.get(time.Now()); !loading {
		t.Error("the first reading is not loading")
	}
	h.read()
	if _, loading, err := h.get(time.Now()); loading || err == nil {
		t.Errorf("after a failure: loading %v, %v", loading, err)
	}
	if wait := time.Until(h.next); wait > firstRetry {
		t.Errorf("without a reading it is asked again in %s", wait)
	}
	f.pods, f.err = map[string][]float64{"shop/web-1": {1}}, nil
	h.read()
	f.err = errors.New("no answer")
	h.read()
	if pods, loading, _ := h.get(time.Now()); len(pods) != 1 || loading {
		t.Errorf("a failure lost what was known: %v", pods)
	}
}

// Costs without the reading are asked for again soon, and savings say so.
func TestQuietPending(t *testing.T) {
	cfg := &config.Config{}
	s := &Server{config: cfg, usage: usage.NewCollector(time.Minute), k8sClient: kubernetes.NewClientWithClientset(fake.NewClientset()), traffic: &trafficHistory{reader: &fakeTraffic{}, running: true}}
	if r := s.allSavings(context.Background()); !slices.Contains(r.Pending, quietPart) || s.costs.last != nil {
		t.Errorf("while reading: pending %q, costs kept: %v", r.Pending, s.costs.last != nil)
	}
	s = &Server{config: cfg, usage: s.usage, k8sClient: s.k8sClient, traffic: &trafficHistory{err: errors.New("no answer"), next: time.Now().Add(time.Hour)}}
	if r := s.allSavings(context.Background()); !slices.Contains(r.Missing, quietPart+" ("+askedAgain+")") || s.costs.last == nil {
		t.Errorf("after a failure: missing %q, costs kept: %v", r.Missing, s.costs.last != nil)
	}
}

// A Prometheus without the metric is another reason.
func TestQuietWithoutMetrics(t *testing.T) {
	s := &Server{config: &config.Config{}, usage: usage.NewCollector(time.Minute), k8sClient: kubernetes.NewClientWithClientset(fake.NewClientset()), traffic: &trafficHistory{pods: map[string][]float64{}, next: time.Now().Add(time.Hour)}}
	if r := s.allSavings(context.Background()); !slices.Contains(r.Missing, quietPart+" (Prometheus has no network traffic of pods)") {
		t.Errorf("missing %q", r.Missing)
	}
}

func TestQuietWorkloads(t *testing.T) {
	pod := func(ns, workload, name, kind string, cores float64) TopologyPod {
		return TopologyPod{Namespace: ns, Name: name, WorkloadName: workload, WorkloadType: kind, Usage: &usage.PodUsage{CPUCores: cores}}
	}
	bare := pod("shop", "", "bare", "pod", 0)
	unread := pod("shop", "unread", "unread-1", "deployment", 0)
	unread.Usage = nil
	nodes := []TopologyNode{
		{Pods: []TopologyPod{
			pod("shop", "tool", "tool-1", "deployment", 0.001), pod("shop", "half", "half-1", "deployment", 0), pod("shop", "worker", "worker-1", "deployment", 0.5),
			pod("shop", "agent", "agent-1", "daemonset", 0), pod("kube-system", "dns", "dns-1", "deployment", 0), pod("shop", "young", "young-1", "deployment", 0), bare, unread,
		}},
		{Pods: []TopologyPod{pod("shop", "tool", "tool-2", "deployment", 0), pod("shop", "half", "half-2", "deployment", 0), pod("shop", "half", "half-3", "deployment", 0)}},
	}
	low := []float64{1e6, 2e6, 1e6, 1e6}
	traffic := map[string][]float64{
		"shop/tool-1": low, "shop/tool-2": {8e6, 1e6, 0}, "shop/half-1": low, "shop/half-2": {1e6, 40e6, 1e6}, "shop/half-3": low, "shop/worker-1": low, "shop/agent-1": low,
		"kube-system/dns-1": low, "shop/young-1": low[:2], "shop/bare": low, "shop/unread-1": low,
	}
	workload := func(name string, cost float64) WorkloadCost {
		return WorkloadCost{Name: name, CostSplit: CostSplit{CostPerMonth: cost}}
	}
	r := &CostReport{Namespaces: []NamespaceCost{
		{Name: "shop", Workloads: []WorkloadCost{workload("tool", 5), workload("half", 5), workload("worker", 5), workload("agent", 5), workload("young", 5), workload("bare", 7), workload("unread", 5)}},
		{Name: "kube-system", Workloads: []WorkloadCost{workload("dns", 5)}},
	}}
	attachQuiet(r, nodes, nil)
	if x := quietSaving(r, "$"); x.PerMonth != 0 {
		t.Errorf("without readings: %+v", x)
	}
	attachQuiet(r, nodes, traffic)
	for _, ns := range r.Namespaces {
		for _, w := range ns.Workloads {
			if want := w.Name == "tool" || w.Name == "bare"; (w.Quiet != nil) != want {
				t.Errorf("%s: quiet = %+v, want %v", w.Name, w.Quiet, want)
			}
		}
	}
	if q := r.Namespaces[0].Workloads[0].Quiet; q.Days != 3 || q.MBPerDay != 8 {
		t.Errorf("tool = %+v", q)
	}
	r.Namespaces[0].Workloads[0].StoragePerMonth = 2
	x := quietSaving(r, "$")
	if x.Title != "2 workloads hardly get any traffic" || x.PerMonth != 12 || !x.UpTo || x.Path != "/cluster/workloads?show=quiet" || !strings.HasPrefix(x.Mind[0], "They hold $12.00 of the cluster. Nodes cost less only when") ||
		!strings.Contains(x.Mind[1], "at most 10 MB a day over 3 days or more") || x.Mind[2] != "Cost the most: shop/bare ($7.00), shop/tool ($5.00)." {
		t.Errorf("saving = %+v", x)
	}
	// With Karpenter it is known what would really go.
	r.keepsKnown, r.Spare = true, &NodesToSpare{Nodes: 1}
	if x := quietSaving(r, "$"); x.PerMonth != 2 || !strings.HasSuffix(x.Mind[0], "no node could go today, other than 1 node that could go already when no job runs. Deleting their volumes saves $2.00.") {
		t.Errorf("without a node to go = %+v", x)
	}
	r.quietKeeps = &NodesToSpare{Nodes: 2, CostPerMonth: 9}
	if x := quietSaving(r, "$"); x.PerMonth != 11 || !strings.Contains(x.Mind[0], "but without them 2 nodes could go today, for $9.00.") {
		t.Errorf("with nodes to go = %+v", x)
	}
	r.Namespaces[0].Workloads = r.Namespaces[0].Workloads[:1]
	if x := quietSaving(r, "$"); x.Title != "1 workload hardly gets any traffic" || len(x.Mind) != 3 {
		t.Errorf("one = %+v", x)
	}
}
