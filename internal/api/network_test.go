package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

const testGB = float64(bytesPerGB)

func networkFixture(prices *awspricing.TransferPrices) *NetworkCost {
	pod := func(namespace, name, workload string, host bool) TopologyPod {
		return TopologyPod{Namespace: namespace, Name: name, WorkloadName: workload, HostNetwork: host}
	}
	nodes := []TopologyNode{
		{Zone: "a", Pods: []TopologyPod{pod("shop", "web-7d-aaa", "web", false), pod("kube-system", "proxy-aaa", "proxy", true), pod("gateway", "envoy-out-5f-aaa", "envoy-out", false)}},
		{Zone: "b", Pods: []TopologyPod{pod("gateway", "envoy-in-5f-aaa", "envoy-in", false), pod("vpn", "door-0", "door", false)}},
	}
	day := &usage.NetworkDay{
		Sent: map[string]float64{
			"shop/web-7d-aaa": 6 * testGB, "shop/web-7d-old": 2 * testGB, "shop/job-1": testGB,
			"kube-system/proxy-aaa": 900 * testGB, "kube-system/proxy-old": 900 * testGB, // the whole node
			"gateway/envoy-out-5f-aaa": 5 * testGB, "gateway/envoy-in-5f-aaa": testGB, "vpn/door-0": 3 * testGB,
		},
		Received: map[string]float64{
			"shop/web-7d-aaa": 4 * testGB, "scan/scan-1": 30 * testGB, // a Job that is gone
			"kube-system/proxy-aaa": 900 * testGB,
		},
		NodesSent: 12 * testGB, NodesReceived: 42 * testGB,
		Routes: []usage.RouteTraffic{
			{Namespace: "shop", Name: "public", Gateway: "gateway/envoy-out-5f-aaa", Bytes: testGB},
			{Namespace: "shop", Name: "public", Gateway: "gateway/envoy-out-5f-old", Bytes: testGB}, // a pod that is gone
			{Namespace: "shop", Name: "inside", Gateway: "gateway/envoy-in-5f-aaa", Bytes: 9 * testGB},
		},
	}
	balancers := []kubernetes.LoadBalancer{
		{Namespace: "gateway", Name: "out", Pods: []string{"envoy-out-5f-aaa"}}, {Namespace: "gateway", Name: "in", Internal: true, Pods: []string{"envoy-in-5f-aaa"}},
		{Namespace: "vpn", Name: "door", Pods: []string{"door-0"}},
	}
	return buildNetwork(day, nodes, balancers, prices)
}

func TestBuildNetwork(t *testing.T) {
	n := networkFixture(&awspricing.TransferPrices{Internet: 0.1, Zone: 0.01, NAT: 0.05})
	if !near(n.GBPerDay, 18) || n.Senders[0] != (NetworkSender{Namespace: "shop", Name: "web", GBPerDay: 8}) || n.Zones != 2 {
		t.Errorf("sent %v in %d zones: %+v", n.GBPerDay, n.Zones, n.Senders)
	}
	if last := n.Senders[len(n.Senders)-1]; last.Name != "envoy-in" && last.Name != goneName {
		t.Errorf("senders %+v", n.Senders)
	}
	if len(n.Routes) != 1 || n.Routes[0].Name != "public" || !near(n.Routes[0].CostPerMonth, 2*daysPerMonth*0.1) || !near(n.InternetPerDay, 2) {
		t.Errorf("routes %+v", n.Routes)
	}
	if len(n.Exposed) != 1 || n.Exposed[0].Name != "door" || !near(n.ExposedAtMost, 3*daysPerMonth*0.1) || !near(n.ZonesAtMost, 12*daysPerMonth*0.02) {
		t.Errorf("exposed %+v at most %v, zones at most %v", n.Exposed, n.ExposedAtMost, n.ZonesAtMost)
	}
	if len(n.Receivers) != 2 || n.Receivers[0] != (NetworkSender{Namespace: "scan", Name: goneName, GBPerDay: 30}) || !near(n.ReceivedPerDay, 34) || !near(n.OutsidePerDay, 30) || !near(n.OutsideNAT, 30*daysPerMonth*0.05) {
		t.Errorf("received %v, from outside %v at %v: %+v", n.ReceivedPerDay, n.OutsidePerDay, n.OutsideNAT, n.Receivers)
	}
	// A Job that is still trying: its pods have its name, and only one runs.
	again := buildNetwork(&usage.NetworkDay{Received: map[string]float64{"scan/job-5c-a": testGB, "scan/job-5c-b": 2 * testGB, "scan/job-5c-c": 3 * testGB}},
		[]TopologyNode{{Pods: []TopologyPod{{Namespace: "scan", Name: "job-5c-c", WorkloadName: "job-5c"}}}}, nil, nil)
	if want := (NetworkSender{Namespace: "scan", Name: "job-5c", GBPerDay: 3, pods: 2, largestGB: 2}); len(again.gone) != 1 || again.gone[0] != want || !near(again.Receivers[0].GBPerDay, 6) {
		t.Errorf("gone %+v of %+v", again.gone, again.Receivers)
	}
	// Without the traffic of the nodes, all that pods sent may have left them.
	day := &usage.NetworkDay{Sent: map[string]float64{"shop/web-1": testGB}}
	if n := buildNetwork(day, []TopologyNode{{Zone: "a"}, {Zone: "b"}}, nil, &awspricing.TransferPrices{Zone: 0.01, NAT: 0.05}); !near(n.ZonesAtMost, daysPerMonth*0.02) || n.OutsidePerDay+n.OutsideNAT != 0 || n.Receivers == nil {
		t.Errorf("without nodes: %+v", n)
	}
	if n := networkFixture(nil); n.Prices != nil || n.Routes[0].CostPerMonth != 0 || n.ZonesAtMost+n.ExposedAtMost != 0 || !near(n.GBPerDay, 18) {
		t.Errorf("without prices: %+v", n)
	}
}

func TestNetworkInTheCosts(t *testing.T) {
	r := buildCosts([]TopologyNode{costNode("general", 100, costPod("shop", "web", 5, 50, nil))}, nil)
	addNetwork(r, networkFixture(&awspricing.TransferPrices{Internet: 0.1, Zone: 0.01, NAT: 0.05}))
	want := 2 * daysPerMonth * 0.1
	sum := r.FreePerMonth
	for _, ns := range r.Namespaces {
		sum += ns.total()
	}
	if !near(r.InternetPerMonth, want) || !near(r.CostPerMonth, 100+want) || !near(sum, r.CostPerMonth) {
		t.Errorf("internet %v, all %v, parts %v", r.InternetPerMonth, r.CostPerMonth, sum)
	}
	recorded := 0.0
	for _, row := range costRows(r, time.Now(), time.Hour) {
		if row.Kind == costhistory.Internet {
			recorded += row.Cost
			if row.Namespace != "shop" || row.Name != "public" || !near(row.Units, 2) {
				t.Errorf("row %+v", row)
			}
		}
	}
	if !near(recorded, want/hoursPerMonth) {
		t.Errorf("recorded %v", recorded)
	}
	text, err := costsText(r, nil, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "pods sent 18 GB. Where to is not measured", "- shop/web: 8 GB a day", "pods received 34 GB. Where from is not measured", "- scan/"+goneName+": 30 GB a day", "At least 30 GB a day came from outside the cluster", "NAT gateway", "route shop/public answered 2 GB a day to the internet", "a limit, not an estimate", "right behind a public load balancer")
	text, _ = costsText(r, nil, "shop", "$", noLink)
	wantAll(t, text, "pods sent 9 GB", "pods received 4 GB", "route shop/public")
	if strings.Contains(text, "outside the cluster") {
		t.Error("what came from outside is of no namespace")
	}
	r.Network.MissedHours = 4
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "4 of the last 24 hours could not be read yet")
	r.Network = networkFixture(nil)
	text, _ = costsText(r, nil, "", "$", noLink)
	wantAll(t, text, "no price for traffic")
}

type fakeNetwork struct {
	day *usage.NetworkDay
	err error
}

func (f *fakeNetwork) Network(context.Context) (*usage.NetworkDay, error) { return f.day, f.err }

func TestNetworkHistory(t *testing.T) {
	var none *networkHistory
	if day, loading := none.get(time.Now()); day != nil || loading {
		t.Error("without Prometheus there is nothing to wait for")
	}
	f := &fakeNetwork{day: &usage.NetworkDay{Sent: map[string]float64{"shop/web-1": testGB}}}
	h := &networkHistory{reader: f, running: true}
	if day, loading := h.get(time.Now()); day != nil || !loading || h.failed() {
		t.Error("it is still being read")
	}
	h.read()
	s := &Server{network: h}
	if n, loading := s.networkCost(context.Background(), nil, nil); loading || n == nil || !near(n.GBPerDay, 1) || n.Senders[0].Name != goneName {
		t.Errorf("%+v, %v", n, loading)
	}
	// A newer one with hours missing does not replace it, and is read again soon.
	f.day = &usage.NetworkDay{Sent: map[string]float64{"shop/web-1": 2 * testGB}, MissedHours: 4}
	h.read()
	if day, _ := h.get(time.Now()); day.MissedHours != 0 || time.Until(h.next) > networkRetry {
		t.Errorf("kept %+v until %v", day, h.next)
	}
	h.at = time.Now().Add(-2 * networkKept)
	h.read()
	if n, _ := s.networkCost(context.Background(), nil, nil); n.MissedHours != 4 || !near(n.GBPerDay, 2) {
		t.Errorf("an old one is kept: %+v", n)
	}
	f.err = errors.New("down")
	h.read()
	if day, loading := h.get(time.Now()); day == nil || loading {
		t.Error("what was read before is gone")
	}
	h = &networkHistory{reader: f}
	h.read()
	if n, loading := (&Server{network: h}).networkCost(context.Background(), nil, nil); n != nil || loading || !h.failed() {
		t.Error("a reading that failed is not waited for")
	}
}
