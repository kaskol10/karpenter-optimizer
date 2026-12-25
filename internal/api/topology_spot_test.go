package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/spotmarket"
)

func TestAttachTopologyInterruption(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"dataAsOf":%[1]q,"bandsAsOf":%[1]q,"rows":[{"instanceType":"c6a.xlarge","evictionRate":3,"bandChange7d":1}]}`,
			time.Now().UTC().Format(time.RFC3339))
	}))
	defer srv.Close()
	m, err := spotmarket.New(srv.URL, "eu-west-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	nodes := []TopologyNode{
		{Name: "spot", InstanceType: "c6a.xlarge", CapacityType: "spot"},
		{Name: "on-demand", InstanceType: "c6a.xlarge", CapacityType: "on-demand"},
		{Name: "unlisted", InstanceType: "m5.large", CapacityType: "spot"},
	}

	info := (&Server{spotMarket: m}).attachTopologyInterruption(nodes)

	if info == nil || info.Source != "127.0.0.1" || info.AsOf == "" || info.InterruptionAsOf == "" {
		t.Errorf("info = %+v", info)
	}
	if r := nodes[0].Interruption; r == nil || r.Band != 3 || r.Label != "15-20%" || *r.Change7d != 1 {
		t.Errorf("spot node = %+v", r)
	}
	if nodes[1].Interruption != nil || nodes[2].Interruption != nil {
		t.Error("on-demand and unlisted nodes have no interruption rate")
	}
}

func TestAttachTopologyInterruptionOff(t *testing.T) {
	t.Parallel()
	nodes := []TopologyNode{{Name: "spot", InstanceType: "c6a.xlarge", CapacityType: "spot"}}
	if info := (&Server{}).attachTopologyInterruption(nodes); info != nil || nodes[0].Interruption != nil {
		t.Errorf("off must add nothing, got %+v / %+v", info, nodes[0].Interruption)
	}
}
