package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/footprintestimate"
	"github.com/karpenter-optimizer/internal/usage"
)

func carbonNode(instanceType, zone string, pods ...TopologyPod) TopologyNode {
	n := costNode("general", 100, pods...)
	n.InstanceType, n.Zone = instanceType, zone
	return n
}

func TestBuildCarbon(t *testing.T) {
	rows := []footprintestimate.Row{
		{Day: "2030-01-01", InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 24, KgManufacturing: 1, KgElectricity: 2},
		{Day: "2030-01-02", InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 48, KgManufacturing: 1, KgElectricity: 3.2},
		{Day: "2030-01-02", InstanceType: "m5.large", Region: "us-east-1", NodeHours: 24, KgElectricity: 90},
		{Day: "2030-01-03", InstanceType: "c5.large", Region: "eu-west-1", NodeHours: 24, Reason: "no_hardware_profile"},
	}
	nodes := []TopologyNode{
		carbonNode("m5.large", "eu-west-1a", costPod("shop", "web", 4, 20, &usage.PodUsage{CPUCores: 1, MemoryGiB: 10}), costPod("tools", "ci", 2, 0, nil)),
		carbonNode("c5.large", "eu-west-1b", costPod("shop", "web", 1, 1, nil)),
		carbonNode("m5.large", ""),
	}
	price := *nodes[0].CostPerHour
	r := buildCarbon(nodes, rows)
	month := 7.2 / 72 * hoursPerMonth // the average of both days, by node hours
	if !near(r.KgPerMonth, month) || !near(r.UsedKgPerMonth, month*0.1) || !near(r.IdleKgPerMonth, month*0.2) || !near(r.UnmeasuredKgPerMonth, month*0.1) || !near(r.FreeKgPerMonth, month*0.6) {
		t.Errorf("split of %v: %+v", month, r)
	}
	if r.Nodes != 3 || r.NotEstimated != 2 || r.FirstDay != "2030-01-01" || r.LastDay != "2030-01-02" {
		t.Errorf("coverage: %+v", r)
	}
	if len(r.Workloads) != 2 || r.Workloads[0].Name != "web" || !near(r.Workloads[0].KgPerMonth, month*0.3) || r.Workloads[1].Namespace != "tools" {
		t.Errorf("workloads: %+v", r.Workloads)
	}
	if *nodes[0].CostPerHour != price {
		t.Error("the prices of the nodes must stay as they are")
	}

	var b strings.Builder
	carbonText(&b, r)
	wantAll(t, b.String(), "about 73.0 kg CO2e, 10% of it for what is really used.", "2 nodes have no estimate and are left out.", "Most: shop/web (21.9 kg), tools/ci (7.3 kg).")
	b.Reset()
	carbonText(&b, nil)
	carbonText(&b, buildCarbon(nodes, nil))
	if b.Len() > 0 {
		t.Errorf("nothing estimated, but: %s", b.String())
	}
	r.UnmeasuredKgPerMonth = r.KgPerMonth
	carbonText(&b, r)
	if strings.Contains(b.String(), "really used") {
		t.Errorf("claims use that was not measured: %s", b.String())
	}
}

type brokenEstimates struct{ footprintestimate.Store }

func (brokenEstimates) Rows(string, string) ([]footprintestimate.Row, error) {
	return nil, errors.New("down")
}

func TestCarbonReport(t *testing.T) {
	now := time.Date(2030, 2, 1, 12, 0, 0, 0, time.UTC)
	if r, err := (&Server{}).carbonReport(nil, now); r != nil || err != nil {
		t.Errorf("off: %v %v", r, err)
	}
	s := &Server{footprintEstimate: &footprintEstimateState{store: brokenEstimates{}}}
	if _, err := s.carbonReport(nil, now); err == nil || !strings.Contains(err.Error(), "down") {
		t.Errorf("a store that fails: %v", err)
	}
}

func TestGetFootprintWorkloads(t *testing.T) {
	gin.SetMode(gin.TestMode)
	get := func(s *Server) (int, CarbonReport) {
		r := gin.New()
		r.GET("/footprint/workloads", s.getFootprintWorkloads)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/footprint/workloads", nil))
		var out CarbonReport
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := get(&Server{config: &config.Config{}}); code != http.StatusOK || out.Enabled || out.Workloads == nil {
		t.Errorf("off: %d %+v", code, out)
	}
	if code, _ := get(&Server{footprintEstimate: &footprintEstimateState{store: footprintestimate.NewMemStore(0)}}); code != http.StatusServiceUnavailable {
		t.Errorf("no cluster: %d", code)
	}
}
