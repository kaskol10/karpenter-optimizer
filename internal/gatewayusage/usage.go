// Package gatewayusage keeps per-day LiteLLM gateway usage for every
// (team, API key, model) combination: input, cached input and output tokens,
// requests, failures, spend and the time-to-first-token histogram.
//
// It answers the usage questions a customer dashboard asks (this month, a
// closed month, one key, one model) from its own store, so nothing depends on
// how long Prometheus keeps the gateway's metrics.
//
// The sampler scrapes each LiteLLM replica's /metrics, Extract reads one
// replica's cumulative counters into a Snapshot, and Diff turns two successive
// snapshots into the Deltas the Store folds into per-day rows. Two backends
// implement Store: in memory (default, resets on restart) and Postgres.
package gatewayusage

import (
	"math"
	"sort"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
)

// LiteLLM labels the usage is keyed by. requested_model is the name the caller
// asked for (an alias such as "eu/chat"), not the deployment behind it.
const (
	labelTeam  = "team_alias"
	labelKey   = "api_key_alias"
	labelModel = "requested_model"
	// labelBaseModel is the deployment's model name, the fallback when a
	// series carries no requested model.
	labelBaseModel = "model"
)

// InfLe is how the +Inf histogram bucket is stored, matching llmhealth.
const InfLe = 1e308

// Key identifies one usage series.
type Key struct {
	Team   string `json:"team"`
	APIKey string `json:"key"`
	Model  string `json:"model"`
}

// Counters are the values kept for a Key. In a Snapshot they are cumulative
// since the replica started; in a Delta and a Row they cover one interval or
// one day. Input counts every prompt token, cached ones included.
type Counters struct {
	Input    float64 `json:"input"`
	Cached   float64 `json:"cachedInput"`
	Output   float64 `json:"output"`
	Requests float64 `json:"requests"`
	Failed   float64 `json:"failed"`
	Spend    float64 `json:"spend"`
	// SpendNoCache is Spend plus what the cached input tokens would have cost
	// at the full input price. It is filled when the delta is recorded, with
	// the prices of that moment, and is never part of a Snapshot.
	SpendNoCache float64 `json:"spendNoCache"`
}

func (c *Counters) add(o Counters) {
	c.Input += o.Input
	c.Cached += o.Cached
	c.Output += o.Output
	c.Requests += o.Requests
	c.Failed += o.Failed
	c.Spend += o.Spend
	c.SpendNoCache += o.SpendNoCache
}

func (c Counters) isZero() bool { return c == Counters{} }

// Buckets is a time-to-first-token histogram: cumulative count per upper
// bound in seconds (InfLe for +Inf), as Prometheus exposes it.
type Buckets map[float64]float64

func (b Buckets) add(o Buckets) {
	for le, n := range o {
		b[le] += n
	}
}

// Snapshot is one replica's cumulative usage at one scrape.
type Snapshot struct {
	Counters map[Key]Counters
	TTFT     map[Key]Buckets
}

// keyOf builds a Key from a series' label values. LiteLLM writes the string
// "None" for a label it has no value for; that becomes "". A series without a
// requested model (some LiteLLM versions leave it out of the token and spend
// counters) is filed under the deployment's model name instead.
func keyOf(team, apiKey, requested, model string) Key {
	clean := func(v string) string {
		if v == "None" {
			return ""
		}
		return v
	}
	k := Key{Team: clean(team), APIKey: clean(apiKey), Model: clean(requested)}
	if k.Model == "" {
		k.Model = clean(model)
	}
	return k
}

// Extract reads one LiteLLM replica's parsed /metrics into a Snapshot.
func Extract(m *llmhealth.Metrics) Snapshot {
	s := Snapshot{Counters: map[Key]Counters{}, TTFT: map[Key]Buckets{}}
	read := func(metric string, set func(*Counters, float64)) {
		for _, g := range m.LabelGroupValues(metric, labelTeam, labelKey, labelModel, labelBaseModel) {
			k := keyOf(g.Labels[0], g.Labels[1], g.Labels[2], g.Labels[3])
			c := s.Counters[k]
			set(&c, g.Value)
			s.Counters[k] = c
		}
	}
	read("litellm_input_tokens_metric", func(c *Counters, v float64) { c.Input += v })
	read("litellm_input_cached_tokens_metric", func(c *Counters, v float64) { c.Cached += v })
	read("litellm_output_tokens_metric", func(c *Counters, v float64) { c.Output += v })
	read("litellm_proxy_total_requests_metric", func(c *Counters, v float64) { c.Requests += v })
	read("litellm_proxy_failed_requests_metric", func(c *Counters, v float64) { c.Failed += v })
	read("litellm_spend_metric", func(c *Counters, v float64) { c.Spend += v })
	for _, g := range m.BucketGroupValues("litellm_llm_api_time_to_first_token_metric", labelTeam, labelKey, labelModel, labelBaseModel) {
		k := keyOf(g.Labels[0], g.Labels[1], g.Labels[2], g.Labels[3])
		b := s.TTFT[k]
		if b == nil {
			b = Buckets{}
			s.TTFT[k] = b
		}
		b[g.Le] += g.Count
	}
	return s
}

// Delta is what one Key added during one sampling interval.
type Delta struct {
	Key
	Counters
	TTFT Buckets
	TS   time.Time
}

// Diff returns what cur added over prev for one replica.
//
// A series absent from prev was created since the last scrape, so its whole
// value is new. A value below its previous one means the replica restarted and
// its counters began again from zero, so the current value is what it added.
// Pass a nil prev for the first scrape of a replica after this process
// started: nothing is known about how old its counters are, so it is only a
// baseline and Diff returns nothing.
func Diff(prev *Snapshot, cur Snapshot, ts time.Time) []Delta {
	if prev == nil {
		return nil
	}
	since := func(now, before float64) float64 {
		if now < before {
			return now
		}
		return now - before
	}
	byKey := map[Key]*Delta{}
	get := func(k Key) *Delta {
		d := byKey[k]
		if d == nil {
			d = &Delta{Key: k, TS: ts}
			byKey[k] = d
		}
		return d
	}
	for k, c := range cur.Counters {
		p := prev.Counters[k]
		d := Counters{
			Input:    since(c.Input, p.Input),
			Cached:   since(c.Cached, p.Cached),
			Output:   since(c.Output, p.Output),
			Requests: since(c.Requests, p.Requests),
			Failed:   since(c.Failed, p.Failed),
			Spend:    since(c.Spend, p.Spend),
		}
		if !d.isZero() {
			get(k).Counters = d
		}
	}
	for k, b := range cur.TTFT {
		p := prev.TTFT[k]
		// The +Inf bucket counts every observation: if it went down, the whole
		// histogram began again.
		reset := b[InfLe] < p[InfLe]
		var added Buckets
		for le, n := range b {
			v := n
			if !reset {
				v = n - p[le]
			}
			if v > 0 {
				if added == nil {
					added = Buckets{}
				}
				added[le] = v
			}
		}
		if added != nil {
			get(k).TTFT = added
		}
	}
	out := make([]Delta, 0, len(byKey))
	for _, d := range byKey {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return less(out[i].Key, out[j].Key) })
	return out
}

func less(a, b Key) bool {
	if a.Team != b.Team {
		return a.Team < b.Team
	}
	if a.APIKey != b.APIKey {
		return a.APIKey < b.APIKey
	}
	return a.Model < b.Model
}

// Query selects stored days. From and To are inclusive UTC days
// ("2006-01-02"). Empty filters match everything; Keys and KeyPrefix are
// alternatives, and a row matching either is kept.
type Query struct {
	From      string
	To        string
	Team      string
	Model     string
	Keys      []string
	KeyPrefix string
}

func (q Query) matches(day string, k Key) bool {
	if day < q.From || day > q.To {
		return false
	}
	if q.Team != "" && k.Team != q.Team {
		return false
	}
	if q.Model != "" && k.Model != q.Model {
		return false
	}
	if len(q.Keys) == 0 && q.KeyPrefix == "" {
		return true
	}
	for _, want := range q.Keys {
		if k.APIKey == want {
			return true
		}
	}
	return q.KeyPrefix != "" && len(k.APIKey) >= len(q.KeyPrefix) && k.APIKey[:len(q.KeyPrefix)] == q.KeyPrefix
}

// Row is one Key's usage on one UTC day.
type Row struct {
	Day string
	Key
	Counters
	TTFT Buckets
}

// Store persists per-day usage. Implementations are safe for concurrent use.
type Store interface {
	// Add folds interval deltas into the totals of their UTC day.
	Add(deltas []Delta) error
	// Rows returns the stored days matching q, ordered by day and Key.
	Rows(q Query) ([]Row, error)
	// FirstDay is the oldest stored day, "" when the store is empty.
	FirstDay() (string, error)
	Close() error
}

// DayOf is the UTC calendar day a sample belongs to.
func DayOf(ts time.Time) string { return ts.UTC().Format("2006-01-02") }

// Quantile estimates quantile q (0..1) of a cumulative histogram by linear
// interpolation inside the bucket that holds it, like Prometheus'
// histogram_quantile. A quantile that falls in the +Inf bucket reports the
// largest finite bound. ok is false for an empty histogram.
func Quantile(b Buckets, q float64) (v float64, ok bool) {
	les := sortedLes(b)
	if len(les) == 0 {
		return 0, false
	}
	total := b[les[len(les)-1]]
	if total <= 0 {
		return 0, false
	}
	target := q * total
	prevLe, prevCount := 0.0, 0.0
	for _, le := range les {
		n := b[le]
		if n >= target {
			if le >= InfLe || n <= prevCount {
				if le >= InfLe {
					return prevLe, true
				}
				return le, true
			}
			return prevLe + (target-prevCount)/(n-prevCount)*(le-prevLe), true
		}
		prevLe, prevCount = le, n
	}
	return prevLe, true
}

// ShareWithin is the share (0..1) of observations at or under limit seconds,
// interpolated when limit is not a bucket bound.
func ShareWithin(b Buckets, limit float64) (share float64, ok bool) {
	les := sortedLes(b)
	if len(les) == 0 {
		return 0, false
	}
	total := b[les[len(les)-1]]
	if total <= 0 {
		return 0, false
	}
	prevLe, prevCount := 0.0, 0.0
	for _, le := range les {
		n := b[le]
		if limit <= le {
			if le >= InfLe {
				return prevCount / total, true
			}
			at := prevCount + (limit-prevLe)/(le-prevLe)*(n-prevCount)
			return math.Min(at/total, 1), true
		}
		prevLe, prevCount = le, n
	}
	return 1, true
}

func sortedLes(b Buckets) []float64 {
	les := make([]float64, 0, len(b))
	for le := range b {
		les = append(les, le)
	}
	sort.Float64s(les)
	return les
}
