package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/footprintestimate"
)

func TestFootprintEstimateNeedsBothSources(t *testing.T) {
	for _, cfg := range []config.Config{{}, {PrometheusURL: "http://p"}, {FootprintEstimateBoaviztaURL: "http://b"}} {
		if st := newFootprintEstimateState(&cfg, nil); st.collector != nil || st.store != nil {
			t.Errorf("%+v must leave the estimate off", cfg)
		}
	}
	st := newFootprintEstimateState(&config.Config{PrometheusURL: "http://p", FootprintEstimateBoaviztaURL: "http://b"}, nil)
	if st.collector == nil || st.storeName != "memory" || st.lifetimeYears != 6 {
		t.Errorf("state = %+v", st)
	}
}

func TestGetFootprintEstimate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	get := func(s *Server, query string) (int, FootprintEstimate) {
		r := gin.New()
		r.GET("/footprint/estimate", s.getFootprintEstimate)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/footprint/estimate"+query, nil))
		var out FootprintEstimate
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, out
	}
	if code, out := get(&Server{config: &config.Config{}}, ""); code != http.StatusOK || out.Enabled || out.ByDay == nil {
		t.Fatalf("off: %d %+v", code, out)
	}
	day := time.Now().UTC().AddDate(0, 0, -1).Format(footprintestimate.DayLayout)
	store := footprintestimate.NewMemStore(0)
	_ = store.ReplaceDay(day, []footprintestimate.Row{{Day: day, InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 24, KgManufacturing: 1, KgElectricity: 2}})
	s := &Server{config: &config.Config{}, footprintEstimate: &footprintEstimateState{store: store, storeName: "memory", lifetimeYears: 6, lastError: "down", nextAt: time.Unix(0, 0).UTC()}}
	code, out := get(s, "?from="+day+"&to="+day)
	if code != http.StatusOK || !out.Enabled || out.Totals.KgCO2e != 3 || out.LastDay != day || out.Error != "down" || out.RetryAt != "1970-01-01T00:00:00Z" || out.LifetimeYears != 6 {
		t.Fatalf("on: %d %+v", code, out)
	}
	// Days after the last stored one are provisional; one that was stored in
	// the meantime counts once.
	next := time.Now().UTC().Format(footprintestimate.DayLayout)
	late := footprintestimate.Row{InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 24, KgElectricity: 4, Provisional: true}
	early := late
	late.Day, early.Day = next, day
	s.footprintEstimate.provisional = []footprintestimate.Row{early, late}
	if _, out := get(s, "?from="+day+"&to="+next); len(out.ByDay) != 2 || out.Totals.KgCO2e != 7 || out.ByDay[0].Provisional || !out.ByDay[1].Provisional || out.LastDay != day {
		t.Errorf("provisional: %+v", out)
	}
	if _, out := get(s, "?from="+day+"&to="+day); out.Totals.KgCO2e != 3 {
		t.Errorf("a provisional day outside the period: %+v", out)
	}
	if code, _ := get(s, "?month=nope"); code != http.StatusBadRequest {
		t.Errorf("bad month: %d", code)
	}
}

func TestFootprintEstimateWaitsLongerEachTime(t *testing.T) {
	for before, want := range map[int]time.Duration{0: 5 * time.Minute, 1: 10 * time.Minute, 4: 80 * time.Minute, 5: 2 * time.Hour, 500: 2 * time.Hour} {
		if got := footprintEstimateWait(before); got != want {
			t.Errorf("after %d failures: %v, want %v", before, got, want)
		}
	}
}
