package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/footprint"
)

type stubFootprintProvider struct{}

func (stubFootprintProvider) Name() string { return "stub" }
func (stubFootprintProvider) Day(context.Context, time.Time) ([]footprint.Row, bool, error) {
	return nil, false, nil
}

func TestNewFootprintStateOffByDefault(t *testing.T) {
	if st := newFootprintState(&config.Config{}); st.provider != nil || st.store != nil {
		t.Fatalf("no provider configured must leave the feature off: %+v", st)
	}
	// A key without its organization is not enough.
	if st := newFootprintState(&config.Config{FootprintScalewaySecretKey: "k"}); st.provider != nil {
		t.Fatal("a key alone must not enable the provider")
	}
	st := newFootprintState(&config.Config{FootprintScalewaySecretKey: "k", FootprintScalewayOrganizationID: "o"})
	if st.provider == nil || st.provider.Name() != "scaleway" || st.storeName != "memory" {
		t.Fatalf("configured state = %+v", st)
	}
}

func TestGetFootprint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	today := time.Now().UTC()
	day := func(back int) string { return today.AddDate(0, 0, -back).Format(footprint.DayLayout) }
	store := footprint.NewMemStore(0)
	_ = store.ReplaceDay(day(1), []footprint.Row{
		{Day: day(1), SKU: "/instance/gpu/zone-1", Category: "instances", KgCO2e: 2, M3Water: 0.002},
		{Day: day(1), SKU: "/storage/block/zone-1", Category: "block_storage", KgCO2e: 2.5},
	})
	_ = store.ReplaceDay(day(2), []footprint.Row{{Day: day(2), SKU: "/instance/gpu/zone-1", Category: "instances", KgCO2e: 1}})

	get := func(s *Server, query string) (int, Footprint) {
		r := gin.New()
		r.GET("/footprint", s.getFootprint)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/footprint"+query, nil))
		var out Footprint
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode %s: %v", w.Body.String(), err)
			}
		}
		return w.Code, out
	}

	// No provider: an empty, disabled answer, not an error.
	code, off := get(&Server{config: &config.Config{}, footprint: &footprintState{}}, "")
	if code != http.StatusOK || off.Enabled || off.Store != "none" || off.ByDay == nil {
		t.Fatalf("off: code=%d %+v", code, off)
	}
	if code, _ := get(&Server{config: &config.Config{}}, ""); code != http.StatusOK {
		t.Fatalf("nil state: code=%d", code)
	}

	st := &footprintState{provider: stubFootprintProvider{}, store: store, storeName: "memory"}
	st.collectedAt, st.lastError = today, "footprint: stub: HTTP 503"
	s := &Server{config: &config.Config{}, footprint: st}
	code, all := get(s, "?from="+day(5)+"&to="+day(0))
	if code != http.StatusOK || !all.Enabled || all.Provider != "stub" || all.Store != "memory" {
		t.Fatalf("code=%d %+v", code, all)
	}
	if all.FirstDay != day(2) || all.LastDay != day(1) || all.CollectedAt == "" || all.Error == "" {
		t.Fatalf("bounds/collection = %+v", all)
	}
	if all.Totals.KgCO2e != 5.5 || len(all.ByDay) != 2 || len(all.BySKU) != 2 || all.ByCategory[0].Name != "instances" {
		t.Fatalf("report = %+v", all.Report)
	}
	if _, one := get(s, "?from="+day(1)+"&to="+day(1)); one.Totals.KgCO2e != 4.5 {
		t.Fatalf("one day = %+v", one.Totals)
	}
	if code, _ := get(s, "?month=nope"); code != http.StatusBadRequest {
		t.Fatalf("bad month: code=%d", code)
	}
}
