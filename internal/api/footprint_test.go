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
	"github.com/karpenter-optimizer/internal/llmhealth"
)

type stubFootprintProvider struct{}

func (stubFootprintProvider) Name() string { return "stub" }
func (stubFootprintProvider) InstanceSKU(instanceType, zone string) string {
	return "/instance/" + instanceType + "/" + zone
}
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

// TestFootprintSample walks the placement sampler through a start, a normal
// tick, a pod that stops answering and a gap nobody observed.
func TestFootprintSample(t *testing.T) {
	st := &footprintState{}
	nodes := []footprint.GPUNode{{Name: "gpu-a", InstanceType: "GPU-LARGE-2", Zone: "zone-2", GPUMemMiB: 160000, GPUCount: 2}}
	pod := func(model string) []llmhealth.PodHealth {
		return []llmhealth.PodHealth{{
			Namespace: "llm", Name: "chat-0", Model: model, Node: "gpu-a",
			GPUDevices: []llmhealth.GPUDevice{{MemoryMiB: 40000, Index: 0}, {MemoryMiB: 40000, Index: 1}},
		}}
	}
	model := func(rows []footprint.ShareRow, name string) float64 {
		for _, r := range rows {
			if r.Model == name {
				return r.Seconds
			}
		}
		return 0
	}
	t0 := time.Date(2026, 3, 17, 10, 0, 0, 0, time.UTC)
	interval := time.Minute

	// The first sample has nothing to measure from.
	if rows := st.sample(nodes, pod("chat"), interval, t0); rows != nil {
		t.Fatalf("first sample = %+v", rows)
	}
	// Half the node's GPU memory for a minute.
	rows := st.sample(nodes, pod("chat"), interval, t0.Add(time.Minute))
	if model(rows, "") != 60 || model(rows, "chat") != 30 {
		t.Fatalf("second sample = %+v", rows)
	}
	// A pod that stops answering still holds its GPU, under its last model.
	rows = st.sample(nodes, pod(""), interval, t0.Add(2*time.Minute))
	if model(rows, "chat") != 30 || model(rows, footprint.UnknownModel) != 0 {
		t.Fatalf("offline pod = %+v", rows)
	}
	// A gap far longer than the interval was not observed: nothing is added.
	if rows := st.sample(nodes, pod("chat"), interval, t0.Add(30*time.Minute)); rows != nil {
		t.Fatalf("after a gap = %+v", rows)
	}
	// A pod that is gone is forgotten: a new one with no model is unknown.
	st.sample(nodes, nil, interval, t0.Add(31*time.Minute))
	rows = st.sample(nodes, pod(""), interval, t0.Add(32*time.Minute))
	if model(rows, footprint.UnknownModel) != 30 {
		t.Fatalf("forgotten pod = %+v", rows)
	}
}

func TestGetFootprintGPUModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	today := time.Now().UTC()
	day := today.AddDate(0, 0, -1).Format(footprint.DayLayout)
	store := footprint.NewMemStore(0)
	gpuSKU := stubFootprintProvider{}.InstanceSKU("GPU-LARGE-2", "zone-2")
	_ = store.ReplaceDay(day, []footprint.Row{
		{Day: day, SKU: gpuSKU, Category: "instances", KgCO2e: 4, M3Water: 0.004},
		{Day: day, SKU: "/storage/block/zone-2", Category: "block_storage", KgCO2e: 3},
	})
	s := &Server{config: &config.Config{}, footprint: &footprintState{provider: stubFootprintProvider{}, store: store, storeName: "memory"}}
	get := func() Footprint {
		r := gin.New()
		r.GET("/footprint", s.getFootprint)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/footprint?from="+day+"&to="+day, nil))
		var out Footprint
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", w.Body.String(), err)
		}
		return out
	}

	// No placement recorded: the split is absent, the rest is unchanged.
	if out := get(); out.GPUModels != nil || out.Totals.KgCO2e != 7 {
		t.Fatalf("no shares: %+v", out)
	}

	key := footprint.ShareKey{InstanceType: "GPU-LARGE-2", Zone: "zone-2"}
	chat := key
	chat.Model = "chat"
	_ = store.AddShares([]footprint.ShareRow{{Day: day, ShareKey: key, Seconds: 1000}, {Day: day, ShareKey: chat, Seconds: 750}})
	out := get()
	if out.GPUModels == nil || out.GPUModels.FirstDay != day || out.GPUModels.Total.KgCO2e != 4 {
		t.Fatalf("gpuModels = %+v", out.GPUModels)
	}
	if len(out.GPUModels.ByModel) != 1 || out.GPUModels.ByModel[0].KgCO2e != 3 || out.GPUModels.ByModel[0].GPUShare != 0.75 || out.GPUModels.Idle.KgCO2e != 1 {
		t.Fatalf("split = %+v", out.GPUModels)
	}
	// The provider's totals are not touched by the split.
	if out.Totals.KgCO2e != 7 {
		t.Fatalf("totals = %+v", out.Totals)
	}
}
