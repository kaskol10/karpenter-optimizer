package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
)

func balancedLoadBalancers() []kubernetes.LoadBalancer {
	return []kubernetes.LoadBalancer{
		{Namespace: "gateway", Name: "public", Type: "network", SharedBy: 1},
		{Namespace: "shop", Name: "web", Type: "application", SharedBy: 2},
		{Namespace: "search", Name: "api", Type: "application", SharedBy: 2},
		{Namespace: "gateway", Name: "other", SharedBy: 1},
	}
}

func balancedCosts() *CostReport {
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "web", 5, 50, nil))}, nil)
	addLoadBalancers(r, balancedLoadBalancers(), map[string]float64{"network": 0.1, "application": 0.2})
	return r
}

func TestAddLoadBalancers(t *testing.T) {
	r := balancedCosts()
	sum := r.FreePerMonth + r.UnsplitPerMonth
	by := map[string]float64{}
	for _, ns := range r.Namespaces {
		sum += ns.total()
		by[ns.Name] = ns.LoadBalancersPerMonth
	}
	if !near(r.LoadBalancersPerMonth, 0.3*hoursPerMonth) || !near(r.CostPerMonth, 100+0.3*hoursPerMonth) || !near(sum, r.CostPerMonth) {
		t.Errorf("load balancers %v, all %v, parts add up to %v", r.LoadBalancersPerMonth, r.CostPerMonth, sum)
	}
	if !near(by["gateway"], 73) || !near(by["shop"], 73) || !near(by["search"], 73) || len(r.LoadBalancers) != 4 || r.LoadBalancers[3].CostPerMonth != nil {
		t.Errorf("by namespace %v, list %+v", by, r.LoadBalancers)
	}
	if !strings.Contains(strings.Join(r.Notes, " "), "1 load balancer has no known price and is left out.") {
		t.Errorf("notes %v", r.Notes)
	}
	text, err := costsText(r, nil, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "$219 (69%) load balancers, without their traffic", "- gateway: $73")
	text, err = costsText(r, nil, "gateway", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "Namespace gateway holds about $73", "Load balancer of public (network): $73, without its traffic.")

	units := map[string]float64{}
	for _, row := range costRows(r, time.Now(), time.Hour) {
		if row.Kind == costhistory.Balancers {
			units[row.Namespace+"/"+row.Name] = row.Units
		}
	}
	if len(units) != 3 || !near(units["gateway/public"], 1) || !near(units["shop/web"], 0.5) {
		t.Errorf("recorded %v", units)
	}
}

// Days before load balancers were recorded must not make the cost go up.
func TestHistoryWithoutLoadBalancersAtFirst(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	days := []string{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04"}
	history := func(from int) *CostHistory {
		var rows []costhistory.Row
		for i, d := range days {
			rows = append(rows, costhistory.Row{Day: d, Kind: costhistory.Hours, Units: 24}, costhistory.Row{Day: d, Kind: costhistory.Workload, Namespace: "shop", Name: "web", Cost: 10, Units: 24})
			if i >= from {
				rows = append(rows, costhistory.Row{Day: d, Kind: costhistory.Balancers, Namespace: "gateway", Name: "public", Cost: 5, Units: 24})
			}
		}
		return buildCostHistory(rows, now)
	}
	if h := history(2); h.LeftOut[costhistory.Balancers] != "2026-01-03" || len(h.Moves) != 0 || !near(h.Before.CostPerMonth, h.After.CostPerMonth) {
		t.Errorf("some days: %+v", h)
	}
	if h := history(0); h.LeftOut != nil || !near(h.After.CostPerMonth, 15.0/24*hoursPerMonth) {
		t.Errorf("all days: %+v", h)
	}
	r := &CostReport{LoadBalancersPerMonth: 50}
	r.CostPerMonth = 150
	r.Recorded = &CostPeriod{CostPerMonth: 100}
	if r.ranOtherwise() {
		t.Error("load balancers that were not recorded look like another cluster")
	}
	r.Recorded.Holders = []CostHolder{{Kind: costhistory.Balancers}}
	if !r.ranOtherwise() {
		t.Error("load balancers were recorded and the rest cost less")
	}
}

func TestReadLoadBalancers(t *testing.T) {
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: "public"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer}}
	svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: "a-1.elb.eu-west-1.amazonaws.com"}}
	for _, c := range []struct {
		resource string
		err      error
		note     string
		list     int
		fails    bool
	}{
		{"", nil, "", 1, false},
		{"services", apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", nil), "may not list Services", 0, false},
		{"ingresses", apierrors.NewForbidden(schema.GroupResource{Resource: "ingresses"}, "", nil), "may not list Ingresses", 1, false},
		{"services", errors.New("down"), "could not be read", 0, true},
	} {
		cs := fake.NewClientset(svc)
		if c.err != nil {
			cs.PrependReactor("list", c.resource, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, c.err })
		}
		s := &Server{k8sClient: kubernetes.NewClientWithClientset(cs)}
		list, _, notes, err := s.loadBalancers(context.Background())
		if len(list) != c.list || (err != nil) != c.fails || !strings.Contains(strings.Join(notes, " "), c.note) {
			t.Errorf("%s %v: %v, %v, %v", c.resource, c.err, list, notes, err)
		}
	}
}
