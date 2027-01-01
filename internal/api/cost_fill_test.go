package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	corev1 "k8s.io/api/core/v1"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

type pastDays map[string]*usage.PastDay

func (p pastDays) PastDay(_ context.Context, end time.Time, _ []string) (*usage.PastDay, error) {
	day := p[end.AddDate(0, 0, -1).Format(costhistory.DayLayout)]
	if day == nil {
		return &usage.PastDay{}, nil
	}
	if day.Hours < 0 {
		return nil, errors.New("too slow")
	}
	return day, nil
}

func pastTestDay(hours float64) *usage.PastDay {
	labels := map[string]string{"node.kubernetes.io/instance-type": "m5.large", "karpenter.sh/nodepool": "general"}
	return &usage.PastDay{Hours: hours,
		Nodes: []usage.PastNode{
			{Name: "a", Labels: labels, Share: 1, CPUCores: 4, MemoryGiB: 8},
			{Name: "b", Labels: labels, Share: 0.25, CPUCores: 4, MemoryGiB: 8}, // six hours
		},
		Pods: []usage.PastPod{
			{Namespace: "shop", Name: "web-7d9c5-aaaaa", Node: "a", OwnerKind: "ReplicaSet", OwnerName: "web-7d9c5", Share: 1, CPUCores: 2, MemoryGiB: 4},
			{Namespace: "shop", Name: "web-7d9c5-bbbbb", Node: "b", OwnerKind: "ReplicaSet", OwnerName: "web-7d9c5", Share: 0.25, CPUCores: 2, MemoryGiB: 4},
			// Half of the day: a quarter of the node for half of its time.
			{Namespace: "shop", Name: "report-29000000-x2x4z", Node: "a", OwnerKind: "Job", OwnerName: "report-29000000", Share: 0.5, CPUCores: 1, MemoryGiB: 1, Use: &usage.PodUsage{MemoryGiB: 2}},
		},
	}
}

func fillServer(t *testing.T) *Server {
	s := mcpTestServer(t)
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.recommender, s.volumeUsage = nil, nil
	s.costRetention = costhistory.DefaultRetention
	s.costHistory = costhistory.NewMemStore(s.costRetention)
	return s
}

func dollar(string, string) (float64, string, bool) { return 1, "aws-pricing-api", true }

func TestFillCosts(t *testing.T) {
	s := fillServer(t)
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	day := func(back int) string { return today.AddDate(0, 0, -back).Format(costhistory.DayLayout) }
	recorded := []costhistory.Row{{Day: day(1), Kind: costhistory.Hours, Units: 3}, {Day: day(0), Kind: costhistory.Hours, Units: 1}}
	if err := s.costHistory.Add(now, recorded); err != nil {
		t.Fatal(err)
	}
	past := pastDays{day(1): pastTestDay(24), day(2): pastTestDay(24), day(3): pastTestDay(24), day(4): pastTestDay(5), day(6): pastTestDay(24)}
	if err := s.fillCosts(t.Context(), past, dollar, now, 0); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.costHistory.Rows(day(20), day(0))
	sum, units, filled, hours := map[string]float64{}, map[string]float64{}, map[string]bool{}, map[string]float64{}
	for _, r := range rows {
		switch r.Kind {
		case costhistory.Filled:
			filled[r.Day] = true
		case costhistory.Hours:
			hours[r.Day] = r.Units
		case costhistory.Price, costhistory.Priced, costhistory.GPU:
			t.Errorf("a price of today on a past day: %+v", r)
		}
		if r.Day == day(2) {
			sum[r.Kind+"/"+r.Name] += r.Cost
			units[r.Kind+"/"+r.Name] += r.Units
		}
	}
	// A day that was recorded in part stays, one with few hours is left out, and
	// it stops where Prometheus does.
	if len(filled) != 2 || !filled[day(2)] || !filled[day(3)] || hours[day(1)] != 3 || hours[day(2)] != 24 {
		t.Fatalf("filled %v, hours %v", filled, hours)
	}
	// 24 and 6 hours of a dollar: web holds half of both, report a quarter of a
	// node (an eighth of its CPU, a quarter of its memory) for half a day.
	report := 24 * (1.0/4 + 2.0/8) / 2 / 2
	if !near(sum["workload/web"], 15) || !near(sum["workload/report"], report) || !near(sum["free/general"], 15-report) {
		t.Errorf("costs = %v, want web 15, report %v", sum, report)
	}
	if !near(units["workload/web"], 1.25*24) || !near(units["workload/report"], 12) || !near(units["free/general"], 1.25*24) {
		t.Errorf("units = %v", units)
	}

	// Only report has a reading: it used the quarter of memory it held, no CPU.
	if use := sum["used/report"]; use != 0 {
		t.Errorf("the use counts as a cost: %v", use)
	}
	if !near(units["used/report"], 24*(2.0/8)/2/2) || !near(units["unmeasured/web"], 15) || units["used/web"] != 0 {
		t.Errorf("use = %v", units)
	}

	// The answers say it, and that they were not recorded.
	period := lastDays(now, 4)
	all, _ := s.spentRows(period)
	spent := s.spent(all, spentFilter{}, now, period)
	if !spent.Days[0].Filled || spent.Days[2].Filled || !near(spent.Cost, 60) {
		t.Errorf("spent = %+v", spent)
	}
	wantAll(t, spentText(spent, "", "USD", "/"), "2 days, the last one "+day(2)+", were before this was installed: worked out from what Prometheus kept")
	if p := recordedPeriod(all); p == nil || p.Filled != 2 || !strings.Contains(leftOutText(p), "Of those days 2 were before this was installed") {
		t.Errorf("period = %+v", p)
	}

	// Once more changes nothing.
	if err := s.fillCosts(t.Context(), past, dollar, now, 0); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.costHistory.Rows(day(20), day(0)); len(again) != len(rows) {
		t.Errorf("%d rows, then %d", len(rows), len(again))
	}
}

// Days recorded at older prices next to days at those of now look like a change.
func TestFillCostsOnlyNewHistory(t *testing.T) {
	s := fillServer(t)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -costFillRecent-1).Format(costhistory.DayLayout)
	if err := s.costHistory.Add(now, []costhistory.Row{{Day: old, Kind: costhistory.Hours, Units: 24}}); err != nil {
		t.Fatal(err)
	}
	yesterday := now.AddDate(0, 0, -1).Format(costhistory.DayLayout)
	if err := s.fillCosts(t.Context(), pastDays{yesterday: pastTestDay(24)}, dollar, now, 0); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.costHistory.Rows(yesterday, yesterday); len(rows) != 0 {
		t.Errorf("an old history was filled: %+v", rows)
	}
}

func TestFillCostsSaysWhyNot(t *testing.T) {
	s := fillServer(t)
	now := time.Now().UTC()
	yesterday := now.AddDate(0, 0, -1).Format(costhistory.DayLayout)
	bare := pastTestDay(24)
	bare.Nodes[0].Labels = nil
	for want, c := range map[string]struct {
		day   *usage.PastDay
		price nodePrice
	}{
		"too slow":         {&usage.PastDay{Hours: -1}, dollar},
		"1 node is not kn": {bare, dollar},
		"no prices":        {pastTestDay(24), nil},
		"no node has":      {pastTestDay(24), func(string, string) (float64, string, bool) { return 0, "", false }},
	} {
		err := s.fillCosts(t.Context(), pastDays{yesterday: c.day}, c.price, now, 0)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
	// A node that is still there says itself what it is.
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{"node.kubernetes.io/instance-type": "m5.large", "karpenter.sh/nodepool": "general"}}}))
	if err := s.fillCosts(t.Context(), pastDays{yesterday: bare}, dollar, now, 0); err != nil {
		t.Error(err)
	}
}

func TestPastStorage(t *testing.T) {
	day := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	now := testStorage()
	for i := range now.Volumes {
		now.Volumes[i].CreatedAt = day.Add(-time.Hour)
	}
	if got := pastStorage(now, day); len(got.Volumes) != len(now.Volumes) || !near(got.Summary.CostPerMonth, now.Summary.CostPerMonth) {
		t.Errorf("volumes of then = %+v", got.Summary)
	}
	if got := pastStorage(now, day.AddDate(0, 0, -1)); len(got.Volumes) != 0 || got.Summary.CostPerMonth != 0 {
		t.Errorf("the day before they were made = %+v", got)
	}
}

func TestPastNodesGPUs(t *testing.T) {
	busy := 25.0
	nodes, _ := pastNodes(&usage.PastDay{Hours: 24, Nodes: []usage.PastNode{
		{Name: "gpu", Labels: map[string]string{"node.kubernetes.io/instance-type": "g5.xlarge"}, Share: 1, CPUCores: 4, MemoryGiB: 8, GPUs: 1, GPUBusy: &busy},
		{Name: "blind", Labels: map[string]string{"node.kubernetes.io/instance-type": "g5.xlarge"}, Share: 1, CPUCores: 4, MemoryGiB: 8, GPUs: 1},
	}, Pods: []usage.PastPod{
		{Namespace: "ai", Name: "model-0", Node: "gpu", OwnerKind: "StatefulSet", OwnerName: "model", Share: 1, GPUs: 1},
		{Namespace: "ai", Name: "other-0", Node: "blind", OwnerKind: "StatefulSet", OwnerName: "other", Share: 1, GPUs: 1},
	}}, nil)
	attachTopologyCost(nodes, dollar)
	r := buildCosts(nodes, nil)
	for _, w := range r.Namespaces[0].Workloads {
		want := map[string][2]float64{"model": {hoursPerMonth / 4.0, 0}, "other": {0, hoursPerMonth}}[w.Name]
		if !near(w.UsedPerMonth, want[0]) || !near(w.UnmeasuredPerMonth, want[1]) {
			t.Errorf("%s used %v, not measured %v, want %v", w.Name, w.UsedPerMonth, w.UnmeasuredPerMonth, want)
		}
	}
}
