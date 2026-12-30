package litellm

import (
	"sort"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
)

const (
	// recentWindow is how far back RecentTraffic looks.
	recentWindow = time.Hour
	// recentStep is the least time between two samples that are kept.
	recentStep = time.Minute
	// recentLeast is the least time watched that says anything.
	recentLeast = 2 * time.Minute
)

// RecentTraffic is what went through the gateway lately. The counters of
// LiteLLM start with its pods, so their totals keep an old failure for weeks
// and hide a new one behind all that went well before.
type RecentTraffic struct {
	// Minutes is how far back it goes: up to 60, less when this app has not
	// watched the gateway that long.
	Minutes        int      `json:"minutes"`
	TotalRequests  int64    `json:"totalRequests"`
	FailedRequests int64    `json:"failedRequests"`
	ErrorRatePct   *float64 `json:"errorRatePct,omitempty"` // nil without requests
	// The latencies are estimated from the histogram buckets of all replicas
	// together, nil without any. LiteLLM does not measure every request, its
	// own part on few of them, so each says how many it is from.
	E2EP95Seconds      *float64      `json:"e2eP95Seconds,omitempty"`
	OverheadP95Seconds *float64      `json:"overheadP95Seconds,omitempty"` // the gateway's own part
	E2ERequests        int64         `json:"e2eRequests"`
	OverheadRequests   int64         `json:"overheadRequests"`
	Models             []RecentModel `json:"models"` // most failures first

	counts map[string]requestCount
	lat    latencies
}

// ModelRecent is what one model did lately.
type ModelRecent struct {
	// The requests are those to the names that lead to this model.
	TotalRequests  int64    `json:"totalRequests"`
	FailedRequests int64    `json:"failedRequests"`
	ErrorRatePct   *float64 `json:"errorRatePct,omitempty"`
	E2EP95Seconds  *float64 `json:"e2eP95Seconds,omitempty"`
	TTFTP95Seconds *float64 `json:"ttftP95Seconds,omitempty"`
}

// ofModel is the part of one model. bridge has the model behind each name that
// callers ask for. It is applied here and not to the counters: a name that
// never got an answer has no model, and with its first one all its old
// failures would look new.
func (r *RecentTraffic) ofModel(model string, bridge map[string]string) *ModelRecent {
	if r == nil {
		return nil
	}
	var sum requestCount
	for name, c := range r.counts {
		if name != "" && bridge[name] == model {
			sum.total += c.total
			sum.failed += c.failed
		}
	}
	return &ModelRecent{
		TotalRequests: int64(sum.total), FailedRequests: int64(sum.failed), ErrorRatePct: share(sum),
		E2EP95Seconds: p95(r.lat[latencyOf{e2eMetric, model}]), TTFTP95Seconds: p95(r.lat[latencyOf{ttftMetric, model}]),
	}
}

// RecentModel is the part of one model, by the name callers ask for: a model
// that never answered has no other name.
type RecentModel struct {
	Model          string   `json:"model"`
	TotalRequests  int64    `json:"totalRequests"`
	FailedRequests int64    `json:"failedRequests"`
	ErrorRatePct   *float64 `json:"errorRatePct,omitempty"`
}

type requestCount struct{ total, failed float64 }

const (
	e2eMetric      = "litellm_request_total_latency_metric"
	overheadMetric = "litellm_overhead_latency_metric"
	ttftMetric     = "litellm_llm_api_time_to_first_token_metric"
)

// latencyOf names a histogram: of one model, or of all with "".
type latencyOf struct{ metric, model string }

// latencies has the cumulative buckets of the latency histograms, by upper
// bound.
type latencies map[latencyOf]map[float64]float64

// readings is what one replica has counted.
type readings struct {
	counts map[string]requestCount
	lat    latencies
}

// recentSample is what a replica has counted at one moment since it was first
// seen, by model; "" is all of them.
type recentSample struct {
	at time.Time
	readings
}

// replicaTraffic follows the counters of one replica.
type replicaTraffic struct {
	raw  *readings // as last read
	last recentSample
	kept []recentSample // oldest first, recentStep apart
}

// grown is how much a counter grew. Far below its last value means the replica
// started again and counts from zero. A little below is an answer of two
// probes at once that came late: nothing new.
func grown(prev, cur float64) float64 {
	switch {
	case cur >= prev:
		return cur - prev
	case cur < prev/2:
		return cur
	}
	return 0
}

// grownBuckets adds to sum how much a histogram grew. Whether the replica
// started again is read from the count of all requests, once for all buckets:
// each on its own could say something else.
func grownBuckets(sum, prev, cur map[float64]float64) map[float64]float64 {
	all, before := largest(cur), largest(prev)
	switch {
	case all < before/2:
		prev = nil
	case all <= before:
		return sum // most models, most minutes: share it
	}
	out := make(map[float64]float64, len(cur))
	for le, n := range sum {
		out[le] = n
	}
	for le, n := range cur {
		out[le] += max(n-prev[le], 0)
	}
	return out
}

func largest(buckets map[float64]float64) float64 {
	most := 0.0
	for _, n := range buckets {
		most = max(most, n)
	}
	return most
}

func (r *replicaTraffic) add(at time.Time, raw readings) {
	if r.raw == nil {
		r.last = recentSample{at: at}
	} else {
		if !at.After(r.last.at) {
			return
		}
		counts := make(map[string]requestCount, len(raw.counts))
		for name, c := range r.last.counts {
			counts[name] = c
		}
		for name, cur := range raw.counts {
			prev, c := r.raw.counts[name], counts[name]
			c.total += grown(prev.total, cur.total)
			c.failed += grown(prev.failed, cur.failed)
			counts[name] = c
		}
		lat := make(latencies, len(raw.lat))
		for of, sum := range r.last.lat {
			lat[of] = sum
		}
		for of, cur := range raw.lat {
			lat[of] = grownBuckets(lat[of], r.raw.lat[of], cur)
		}
		r.last = recentSample{at: at, readings: readings{counts: counts, lat: lat}}
	}
	r.raw = &raw
	if n := len(r.kept); n == 0 || at.Sub(r.kept[n-1].at) >= recentStep {
		r.kept = append(r.kept, r.last)
	}
	// Keep one sample at or before the start of the window, to count from.
	for len(r.kept) > 1 && !r.kept[1].at.After(at.Add(-recentWindow)) {
		r.kept = r.kept[1:]
	}
}

// read takes what RecentTraffic needs from the metrics of one replica.
func read(m *llmhealth.Metrics) readings {
	lat := latencies{}
	for _, metric := range []string{e2eMetric, overheadMetric} {
		if b := m.HistogramBuckets(metric); b != nil {
			lat[latencyOf{metric: metric}] = b
		}
	}
	for _, metric := range []string{e2eMetric, ttftMetric} {
		for model, b := range m.HistogramBucketsBy(metric, "model") {
			lat[latencyOf{metric, model}] = b
		}
	}
	return readings{counts: requestCounts(m), lat: lat}
}

// requestCounts reads the request counters of one replica.
func requestCounts(m *llmhealth.Metrics) map[string]requestCount {
	const total, failed = "litellm_proxy_total_requests_metric", "litellm_proxy_failed_requests_metric"
	var all requestCount
	all.total, _ = m.Total(total)
	all.failed, _ = m.Total(failed)
	out := map[string]requestCount{"": all}
	label := requestCounterLabel(m)
	for _, metric := range []string{total, failed} {
		for _, name := range m.LabelValues(metric, label) {
			if name == "" || name == "None" {
				continue
			}
			var c requestCount
			c.total, _ = m.TotalByLabel(total, label, name)
			c.failed, _ = m.TotalByLabel(failed, label, name)
			out[name] = c
		}
	}
	return out
}

// observeTraffic takes the counters of one replica, read at the given time.
func (p *Prober) observeTraffic(replica string, at time.Time, raw readings) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.traffic[replica]
	if r == nil {
		r = &replicaTraffic{}
		p.traffic[replica] = r
	}
	r.add(at, raw)
}

// recentTraffic adds up the replicas, those that left within the window
// included. nil until the gateway was watched for recentLeast.
func (p *Prober) recentTraffic(now time.Time) *RecentTraffic {
	p.mu.Lock()
	defer p.mu.Unlock()
	start := now.Add(-recentWindow)
	oldest := now
	sum := map[string]requestCount{}
	lat := latencies{}
	for name, r := range p.traffic {
		if r.last.at.Before(start) {
			delete(p.traffic, name)
			continue
		}
		base := r.kept[0]
		for _, s := range r.kept[1:] {
			if s.at.After(start) {
				break
			}
			base = s
		}
		if base.at.Before(oldest) {
			oldest = base.at
		}
		for model, c := range r.last.counts {
			s, b := sum[model], base.counts[model]
			s.total += c.total - b.total
			s.failed += c.failed - b.failed
			sum[model] = s
		}
		for of, buckets := range r.last.lat {
			if lat[of] == nil {
				lat[of] = map[float64]float64{}
			}
			for le, n := range buckets {
				lat[of][le] += n - base.lat[of][le]
			}
		}
	}
	watched := now.Sub(oldest)
	if watched < recentLeast {
		return nil
	}
	all := sum[""]
	e2e, overhead := lat[latencyOf{metric: e2eMetric}], lat[latencyOf{metric: overheadMetric}]
	out := &RecentTraffic{
		Minutes: int(min(watched, recentWindow).Minutes()), TotalRequests: int64(all.total), FailedRequests: int64(all.failed),
		ErrorRatePct: share(all), Models: []RecentModel{},
		E2EP95Seconds: p95(e2e), OverheadP95Seconds: p95(overhead),
		E2ERequests: int64(largest(e2e)), OverheadRequests: int64(largest(overhead)),
		counts: sum, lat: lat,
	}
	for name, c := range sum {
		if name != "" && c.total > 0 {
			out.Models = append(out.Models, RecentModel{Model: name, TotalRequests: int64(c.total), FailedRequests: int64(c.failed), ErrorRatePct: share(c)})
		}
	}
	sort.Slice(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if a.FailedRequests != b.FailedRequests {
			return a.FailedRequests > b.FailedRequests
		}
		if a.TotalRequests != b.TotalRequests {
			return a.TotalRequests > b.TotalRequests
		}
		return a.Model < b.Model
	})
	return out
}

func share(c requestCount) *float64 {
	if c.total <= 0 {
		return nil
	}
	pct := min(c.failed/c.total*100, 100)
	return &pct
}

func p95(buckets map[float64]float64) *float64 {
	v, ok := llmhealth.BucketsQuantile(buckets, 0.95)
	if !ok {
		return nil
	}
	return &v
}
