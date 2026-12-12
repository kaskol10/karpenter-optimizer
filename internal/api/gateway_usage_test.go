package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/gatewayusage"
)

func usageSnap(input float64) gatewayusage.Snapshot {
	k := gatewayusage.Key{Team: "acme", APIKey: "k1", Model: "eu/chat"}
	return gatewayusage.Snapshot{Counters: map[gatewayusage.Key]gatewayusage.Counters{k: {Input: input}}}
}

func sumInput(ds []gatewayusage.Delta) float64 {
	var t float64
	for _, d := range ds {
		t += d.Input
	}
	return t
}

// TestGatewayUsageDeltas walks the sampler through the cases that decide
// whether a replica's counters are a baseline or new usage.
func TestGatewayUsageDeltas(t *testing.T) {
	now := time.Now()
	var u gatewayUsageState

	// First pass after start: a is baselined, b could not be scraped.
	if d := u.deltas([]string{"a", "b"}, map[string]gatewayusage.Snapshot{"a": usageSnap(100)}, now); len(d) != 0 {
		t.Fatalf("first pass must only baseline, got %+v", d)
	}
	// a moved by 20. b answers for the first time: it was already known, so
	// its counters may predate this process and are only a baseline.
	d := u.deltas([]string{"a", "b"}, map[string]gatewayusage.Snapshot{"a": usageSnap(120), "b": usageSnap(900)}, now)
	if got := sumInput(d); got != 20 {
		t.Fatalf("second pass input = %v, want 20", got)
	}
	// A missed scrape of a keeps its baseline: the next one covers both intervals.
	u.deltas([]string{"a", "b"}, map[string]gatewayusage.Snapshot{"b": usageSnap(900)}, now)
	d = u.deltas([]string{"a", "b"}, map[string]gatewayusage.Snapshot{"a": usageSnap(150), "b": usageSnap(905)}, now)
	if got := sumInput(d); got != 35 {
		t.Fatalf("after a missed scrape input = %v, want 35", got)
	}
	// c is a replica the sampler has never been given: it started after the
	// sampler, so everything it counted is new. a is gone and forgotten.
	d = u.deltas([]string{"b", "c"}, map[string]gatewayusage.Snapshot{"b": usageSnap(905), "c": usageSnap(7)}, now)
	if got := sumInput(d); got != 7 {
		t.Fatalf("new replica input = %v, want 7", got)
	}
	if _, kept := u.last["a"]; kept || u.known["a"] {
		t.Fatal("a replica that left must be forgotten")
	}
	// Gateway gone, then back: baseline again.
	u.forget()
	if d := u.deltas([]string{"c"}, map[string]gatewayusage.Snapshot{"c": usageSnap(50)}, now); len(d) != 0 {
		t.Fatalf("after forget must baseline, got %+v", d)
	}
}

func TestGatewayUsageRange(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		month, from, to  string
		wantFrom, wantTo string
		wantErr          bool
	}{
		{wantFrom: "2026-12-01", wantTo: "2026-12-14"},
		{month: "2026-11", wantFrom: "2026-11-01", wantTo: "2026-11-30"},
		{month: "2026-12", wantFrom: "2026-12-01", wantTo: "2026-12-14"}, // in progress: ends today
		{month: "2026-02", wantFrom: "2026-02-01", wantTo: "2026-02-28"},
		{from: "2026-12-03", to: "2026-12-05", wantFrom: "2026-12-03", wantTo: "2026-12-05"},
		{from: "2026-12-03", wantFrom: "2026-12-03", wantTo: "2026-12-14"},
		{month: "december", wantErr: true},
		{from: "2026-12-05", to: "2026-12-03", wantErr: true},
		{from: "2025-01-01", to: "2026-12-03", wantErr: true},
		{from: "03/12/2026", wantErr: true},
	}
	for _, c := range cases {
		from, to, err := gatewayUsageRange(c.month, c.from, c.to, now)
		if (err != nil) != c.wantErr || from != c.wantFrom || to != c.wantTo {
			t.Errorf("range(%q,%q,%q) = %q..%q err=%v, want %q..%q err=%v", c.month, c.from, c.to, from, to, err, c.wantFrom, c.wantTo, c.wantErr)
		}
	}
}

func TestGetGatewayUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := gatewayusage.NewMemStore(0)
	today := time.Now().UTC()
	mine := gatewayusage.Key{Team: "acme", APIKey: "agentic:ana@acme.test:laptop", Model: "eu/chat"}
	theirs := gatewayusage.Key{Team: "acme", APIKey: "agentic:bo@acme.test:ci", Model: "eu/chat-fast"}
	if err := store.Add([]gatewayusage.Delta{
		{Key: mine, Counters: gatewayusage.Counters{Input: 1000, Cached: 700, Output: 100, Requests: 4, Spend: 0.01, SpendNoCache: 0.05}, TTFT: gatewayusage.Buckets{0.5: 3, gatewayusage.InfLe: 4}, TS: today},
		{Key: theirs, Counters: gatewayusage.Counters{Input: 5000, Output: 500, Requests: 9, Failed: 2, Spend: 0.2, SpendNoCache: 0.2}, TS: today},
	}); err != nil {
		t.Fatal(err)
	}
	s := &Server{config: &config.Config{}, gatewayUsage: gatewayUsageState{store: store, storeName: "memory"}}
	r := gin.New()
	r.GET("/usage", s.getGatewayUsage)

	get := func(query string) (int, GatewayUsage) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/usage"+query, nil))
		var out GatewayUsage
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode %s: %v", w.Body.String(), err)
			}
		}
		return w.Code, out
	}

	code, all := get("?team=acme")
	if code != http.StatusOK || all.Store != "memory" || all.FirstDay != today.Format("2006-01-02") {
		t.Fatalf("code=%d store=%q firstDay=%q", code, all.Store, all.FirstDay)
	}
	if all.Totals.Input != 6000 || all.Totals.Cached != 700 || all.Totals.UncachedInput != 5300 || all.Totals.Failed != 2 {
		t.Fatalf("totals = %+v", all.Totals)
	}
	if len(all.ByKey) != 2 || all.ByKey[0].Name != theirs.APIKey || len(all.ByModel) != 2 || len(all.ByDay) != 1 {
		t.Fatalf("groups = %+v", all.Report)
	}

	// A member sees only their own keys.
	_, own := get("?team=acme&keyPrefix=agentic:ana@acme.test:")
	if own.Totals.Input != 1000 || len(own.ByKey) != 1 || own.ByKey[0].Name != mine.APIKey {
		t.Fatalf("own = %+v", own.Report)
	}
	if p := own.Totals.TTFTWithin2sPct; p == nil || *p != 75 {
		t.Fatalf("own within 2s = %v", p)
	}

	if _, other := get("?team=globex"); other.Totals.Input != 0 || len(other.ByKey) != 0 {
		t.Fatalf("another team must see nothing, got %+v", other.Report)
	}
	if _, past := get("?month=2020-01"); past.Totals.Requests != 0 || past.From != "2020-01-01" || past.To != "2020-01-31" {
		t.Fatalf("closed month = %+v", past)
	}
	if code, _ := get("?month=nope"); code != http.StatusBadRequest {
		t.Fatalf("bad month code = %d", code)
	}
}
