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
	Minutes        int           `json:"minutes"`
	TotalRequests  int64         `json:"totalRequests"`
	FailedRequests int64         `json:"failedRequests"`
	ErrorRatePct   *float64      `json:"errorRatePct,omitempty"` // nil without requests
	Models         []RecentModel `json:"models"`                 // most failures first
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

// recentSample is what a replica has counted at one moment since it was first
// seen, by model; "" is all of them.
type recentSample struct {
	at     time.Time
	counts map[string]requestCount
}

// replicaTraffic follows the counters of one replica.
type replicaTraffic struct {
	raw  map[string]requestCount // as last read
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

func (r *replicaTraffic) add(at time.Time, raw map[string]requestCount) {
	if r.raw == nil {
		r.last = recentSample{at: at, counts: map[string]requestCount{}}
	} else {
		if !at.After(r.last.at) {
			return
		}
		counts := make(map[string]requestCount, len(raw))
		for name, c := range r.last.counts {
			counts[name] = c
		}
		for name, cur := range raw {
			prev, c := r.raw[name], counts[name]
			c.total += grown(prev.total, cur.total)
			c.failed += grown(prev.failed, cur.failed)
			counts[name] = c
		}
		r.last = recentSample{at: at, counts: counts}
	}
	r.raw = raw
	if n := len(r.kept); n == 0 || at.Sub(r.kept[n-1].at) >= recentStep {
		r.kept = append(r.kept, r.last)
	}
	// Keep one sample at or before the start of the window, to count from.
	for len(r.kept) > 1 && !r.kept[1].at.After(at.Add(-recentWindow)) {
		r.kept = r.kept[1:]
	}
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
func (p *Prober) observeTraffic(replica string, at time.Time, raw map[string]requestCount) {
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
	}
	watched := now.Sub(oldest)
	if watched < recentLeast {
		return nil
	}
	all := sum[""]
	out := &RecentTraffic{
		Minutes: int(min(watched, recentWindow).Minutes()), TotalRequests: int64(all.total), FailedRequests: int64(all.failed),
		ErrorRatePct: share(all), Models: []RecentModel{},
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
