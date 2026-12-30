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
func counts(total, failed float64, model string) readings {
	return readings{counts: map[string]requestCount{"": {total, failed}, model: {total, failed}}}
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
	p.observeTraffic("a", at(0), readings{counts: map[string]requestCount{"": {1e6, 0}, "chat": {1e6, 0}}})
	p.observeTraffic("a", at(5), readings{counts: map[string]requestCount{"": {1e6 + 40, 30}, "chat": {1e6 + 10, 0}, "new": {30, 30}}})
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
		if len(r.raw.counts) != 2 || r.raw.counts["team/video"] != (requestCount{7, 7}) || r.raw.counts[""] != (requestCount{8, 7}) {
			t.Errorf("raw = %+v", r.raw.counts)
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
# TYPE litellm_request_total_latency_metric histogram
litellm_request_total_latency_metric_bucket{model="chat",le="1"} 7
litellm_request_total_latency_metric_bucket{model="chat",le="+Inf"} 7
`
		p.observeTraffic("a", at(m), read(llmhealth.ParsePrometheus(text)))
	}
	if grew := heap() - before; grew > 5*size {
		t.Errorf("%d samples of 1 MiB keep %d MiB", samples, grew/size)
	}
	runtime.KeepAlive(p)
}

// slow makes the latencies of a replica: so many requests within 1 s, and so
// many within 10 s.
func slow(fast, all float64) readings {
	return readings{lat: latencies{{metric: e2eMetric}: {1: fast, 10: all, 1e308: all}}}
}

func wantP95(t *testing.T, r *RecentTraffic, low, high float64) {
	t.Helper()
	if r == nil || r.E2EP95Seconds == nil || *r.E2EP95Seconds < low || *r.E2EP95Seconds > high {
		t.Errorf("got %+v, want a p95 of %v to %v s", r, low, high)
	}
}

func TestRecentLatencyIsOfThisHour(t *testing.T) {
	p := NewProber("")
	// 9000 slow requests from before, then 100 quick ones.
	p.observeTraffic("a", at(0), slow(0, 9000))
	p.observeTraffic("a", at(5), slow(100, 9100))
	wantP95(t, p.recentTraffic(at(5)), 0.5, 1)
	// Another replica that is slow counts by its requests, not as the worst.
	p.observeTraffic("b", at(0), slow(0, 0))
	p.observeTraffic("b", at(5), slow(0, 2))
	wantP95(t, p.recentTraffic(at(5)), 0.5, 1)
	p.observeTraffic("b", at(6), slow(0, 100))
	wantP95(t, p.recentTraffic(at(6)), 5, 10)
	if n := p.recentTraffic(at(6)).E2ERequests; n != 200 {
		t.Errorf("measured on %d requests, want 200", n)
	}
	// Started again: what it counts now is new.
	p.observeTraffic("b", at(7), slow(20, 20))
	if n := p.traffic["b"].last.lat[latencyOf{metric: e2eMetric}][10]; n != 120 {
		t.Errorf("%v requests after a restart, want 120", n)
	}
	// An answer that came late has nothing new.
	p.observeTraffic("b", at(8), slow(19, 19))
	if n := p.traffic["b"].last.lat[latencyOf{metric: e2eMetric}][10]; n != 120 {
		t.Errorf("%v requests after a late answer, want 120", n)
	}
	if r := p.recentTraffic(at(8)); r.OverheadP95Seconds != nil {
		t.Error("no overhead was measured")
	}
}

func TestRecentLatencyWithoutRequests(t *testing.T) {
	p := NewProber("")
	p.observeTraffic("a", at(0), slow(5, 9))
	p.observeTraffic("a", at(5), slow(5, 9))
	if r := p.recentTraffic(at(5)); r == nil || r.E2EP95Seconds != nil {
		t.Errorf("got %+v, want no latency", r)
	}
}

func TestLatencyAddsUpTheSeries(t *testing.T) {
	m := llmhealth.ParsePrometheus(`# TYPE litellm_request_total_latency_metric histogram
litellm_request_total_latency_metric_bucket{model="a",le="1"} 3
litellm_request_total_latency_metric_bucket{model="a",le="+Inf"} 4
litellm_request_total_latency_metric_bucket{model="b",le="1"} 5
litellm_request_total_latency_metric_bucket{model="b",le="+Inf"} 5
`)
	r := read(m)
	if b := r.lat[latencyOf{metric: e2eMetric}]; len(b) != 2 || b[1] != 8 || b[1e308] != 9 {
		t.Errorf("buckets = %v", b)
	}
	if _, ok := r.lat[latencyOf{metric: overheadMetric}]; ok {
		t.Error("a metric that is not there")
	}
}

// Two names lead to one model. A third never got an answer until now.
func TestRecentOfAModel(t *testing.T) {
	metrics := func(asked, failed, never, answered string) readings {
		text := `# TYPE litellm_proxy_total_requests_metric counter
litellm_proxy_total_requests_metric_total{requested_model="team/chat"} ` + asked + `
litellm_proxy_total_requests_metric_total{requested_model="chat"} 5
litellm_proxy_total_requests_metric_total{requested_model="video"} ` + never + `
# TYPE litellm_proxy_failed_requests_metric counter
litellm_proxy_failed_requests_metric_total{requested_model="team/chat"} ` + failed + `
litellm_proxy_failed_requests_metric_total{requested_model="video"} 800
# TYPE litellm_request_total_latency_metric histogram
litellm_request_total_latency_metric_bucket{model="big",le="1"} ` + answered + `
litellm_request_total_latency_metric_bucket{model="big",le="+Inf"} ` + answered + `
litellm_request_total_latency_metric_bucket{model="other",le="1"} 9
litellm_request_total_latency_metric_bucket{model="other",le="+Inf"} 9
# TYPE litellm_llm_api_time_to_first_token_metric histogram
litellm_llm_api_time_to_first_token_metric_bucket{model="big",le="0.5"} ` + answered + `
litellm_llm_api_time_to_first_token_metric_bucket{model="big",le="+Inf"} ` + answered + `
`
		return read(llmhealth.ParsePrometheus(text))
	}
	p := NewProber("")
	p.observeTraffic("a", at(0), metrics("100", "90", "800", "10"))
	p.observeTraffic("a", at(5), metrics("140", "91", "801", "49"))
	bridge := map[string]string{"team/chat": "big", "chat": "big", "video": "film"}
	r := p.recentTraffic(at(5))
	big := r.ofModel("big", bridge)
	if big.TotalRequests != 40 || big.FailedRequests != 1 || *big.ErrorRatePct != 2.5 {
		t.Errorf("big = %+v", big)
	}
	if big.E2EP95Seconds == nil || *big.E2EP95Seconds > 1 || big.TTFTP95Seconds == nil || *big.TTFTP95Seconds > 0.5 {
		t.Errorf("latencies of big = %+v", big)
	}
	if film := r.ofModel("film", bridge); film.TotalRequests != 1 || film.FailedRequests != 0 {
		t.Errorf("old failures of film look new: %+v", film)
	}
	if other := r.ofModel("other", bridge); other.TotalRequests != 0 || other.E2EP95Seconds != nil || other.ErrorRatePct != nil {
		t.Errorf("other = %+v", other)
	}
	if (*RecentTraffic)(nil).ofModel("big", bridge) != nil {
		t.Error("nothing was watched yet")
	}
}
