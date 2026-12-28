package litellm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

// counts makes the counters of a replica from model, total, failed.
func counts(total, failed float64, model string) map[string]requestCount {
	return map[string]requestCount{"": {total, failed}, model: {total, failed}}
}

func wantRecent(t *testing.T, r *RecentTraffic, minutes int, total, failed int64) {
	t.Helper()
	if r == nil || r.Minutes != minutes || r.TotalRequests != total || r.FailedRequests != failed {
		t.Errorf("got %+v, want %d min, %d of %d", r, minutes, failed, total)
	}
}

func TestRecentTrafficForgetsOldFailures(t *testing.T) {
	p := NewProber("")
	// 9000 failures from before this app started, then 50 more.
	p.observeTraffic("a", at(0), counts(10000, 9000, "chat"))
	if p.recentTraffic(at(0)) != nil {
		t.Error("one reading says nothing")
	}
	p.observeTraffic("a", at(10), counts(10100, 9050, "chat"))
	wantRecent(t, p.recentTraffic(at(10)), 10, 100, 50)
	for m := 11; m <= 90; m++ {
		p.observeTraffic("a", at(m), counts(10100+float64(m-10), 9050, "chat"))
	}
	r := p.recentTraffic(at(90))
	wantRecent(t, r, 60, 60, 0)
	if len(r.Models) != 1 || r.Models[0].Model != "chat" || *r.ErrorRatePct != 0 {
		t.Errorf("models = %+v", r.Models)
	}
	if n := len(p.traffic["a"].kept); n > 62 {
		t.Errorf("%d samples kept", n)
	}
}

func TestRecentTrafficSeesANewOutage(t *testing.T) {
	p := NewProber("")
	p.observeTraffic("a", at(0), map[string]requestCount{"": {1e6, 0}, "chat": {1e6, 0}})
	p.observeTraffic("a", at(5), map[string]requestCount{"": {1e6 + 40, 30}, "chat": {1e6 + 10, 0}, "new": {30, 30}})
	r := p.recentTraffic(at(5))
	wantRecent(t, r, 5, 40, 30)
	if r.Models[0].Model != "new" || r.Models[0].FailedRequests != 30 || *r.Models[0].ErrorRatePct != 100 {
		t.Errorf("models = %+v", r.Models)
	}
}

func TestRecentTrafficAcrossRestarts(t *testing.T) {
	p := NewProber("")
	p.observeTraffic("a", at(0), counts(1000, 100, "chat"))
	p.observeTraffic("b", at(0), counts(1000, 100, "chat"))
	p.observeTraffic("a", at(5), counts(20, 4, "chat"))     // started again
	p.observeTraffic("b", at(5), counts(1010, 101, "chat")) // and then leaves
	p.observeTraffic("a", at(4), counts(900, 90, "chat"))   // came late
	wantRecent(t, p.recentTraffic(at(5)), 5, 30, 5)
	p.observeTraffic("a", at(6), counts(19, 4, "chat")) // two probes at once
	wantRecent(t, p.recentTraffic(at(6)), 6, 30, 5)
	p.observeTraffic("a", at(66), counts(25, 4, "chat"))
	r := p.recentTraffic(at(66))
	if len(p.traffic) != 1 || r.FailedRequests != 0 || r.TotalRequests != 6 {
		t.Errorf("got %+v from %d replicas", r, len(p.traffic))
	}
}

func TestProbeCountsByTheNameAskedFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`# TYPE litellm_proxy_total_requests_metric counter
litellm_proxy_total_requests_metric_total{requested_model="team/video"} 7
litellm_proxy_total_requests_metric_total{requested_model="None"} 1
# TYPE litellm_proxy_failed_requests_metric counter
litellm_proxy_failed_requests_metric_total{requested_model="team/video"} 7
`))
	}))
	defer srv.Close()
	ip, port := splitHostPort(t, srv.URL)
	p := NewProber("")
	if h := p.ProbeAll(context.Background(), []PodRef{{IP: ip, Port: port}}); h.Recent != nil {
		t.Errorf("recent = %+v after one probe", h.Recent)
	}
	for _, r := range p.traffic {
		if len(r.raw) != 2 || r.raw["team/video"] != (requestCount{7, 7}) || r.raw[""] != (requestCount{8, 7}) {
			t.Errorf("raw = %+v", r.raw)
		}
	}
}

// The model names are cut out of the metrics text. Kept as they are, each one
// would hold on to the whole text, many MB a minute.
func TestRecentTrafficDoesNotKeepTheMetricsText(t *testing.T) {
	const samples, size = 50, 1 << 20
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	p := NewProber("")
	before := heap()
	for m := 0; m < samples; m++ {
		text := "# " + strings.Repeat("x", size) + `
# TYPE litellm_proxy_total_requests_metric counter
litellm_proxy_total_requests_metric_total{requested_model="chat"} 7
`
		p.observeTraffic("a", at(m), requestCounts(llmhealth.ParsePrometheus(text)))
	}
	if grew := heap() - before; grew > 5*size {
		t.Errorf("%d samples of 1 MiB keep %d MiB", samples, grew/size)
	}
	runtime.KeepAlive(p)
}
