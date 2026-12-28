package gatewaydash

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	day = 24 * time.Hour
	// parallelism is how many queries run at once, for all the people who
	// have the page open together: a gateway exports tens of thousands of
	// series, and its Prometheus has other work.
	parallelism = 6
	// toStep is how often the end of the window moves on.
	toStep = 5 * time.Minute
	// openTTL is how long the part of a day is kept.
	openTTL = 2 * toStep
	// settled is how long after midnight a day counts as complete: metrics
	// can come in late (remote write).
	settled = 10 * time.Minute
	// dayTTL is how long a closed day is kept: it never changes.
	dayTTL       = 40 * day
	queryTimeout = 30 * time.Second
	sep          = "\x1f"
)

// counterMetric is a LiteLLM counter with every label the page filters or
// groups by. It is read once with all of them and summed here, so another
// team, model or panel needs no other query.
type counterMetric struct {
	name   string
	labels []string
	exact  bool // no "_total" to look for (parts of a histogram)
}

func usageMetric(name string, more ...string) *counterMetric {
	return &counterMetric{name: name, labels: append([]string{LabelTeam, LabelModel, LabelKey}, more...)}
}

var (
	mRequests   = usageMetric("litellm_proxy_total_requests_metric", "status_code")
	mFailed     = usageMetric("litellm_proxy_failed_requests_metric")
	mSpend      = usageMetric("litellm_spend_metric")
	mTokens     = usageMetric("litellm_total_tokens_metric")
	mInput      = usageMetric("litellm_input_tokens_metric")
	mCached     = usageMetric("litellm_input_cached_tokens_metric")
	mOutput     = usageMetric("litellm_output_tokens_metric")
	mZeroCost   = usageMetric("litellm_zero_cost_requests")
	mFallbackOK = usageMetric("litellm_deployment_successful_fallbacks", "fallback_model", "exception_class", "exception_status")
	mFallbackNo = usageMetric("litellm_deployment_failed_fallbacks", "fallback_model", "exception_class", "exception_status")
	mRouteOK    = usageMetric("litellm_deployment_success_responses", "model_group", "litellm_model_name", "api_base", "api_provider")
	mRouteFail  = usageMetric("litellm_deployment_failure_responses", "model_group", "litellm_model_name", "api_base", "api_provider")
	mTTFT       = &counterMetric{name: "litellm_llm_api_time_to_first_token_metric_bucket", labels: []string{LabelTeam, LabelModel, LabelKey, "le"}, exact: true}
	mSpeedSum   = &counterMetric{name: "litellm_deployment_latency_per_output_token_sum", labels: []string{"model_group"}, exact: true}
	mSpeedCount = &counterMetric{name: "litellm_deployment_latency_per_output_token_count", labels: []string{"model_group"}, exact: true}
)

func (m *counterMetric) query(seconds int64) string {
	sel := m.name
	if !m.exact {
		// LiteLLM's Prometheus client exports litellm_spend_metric as
		// litellm_spend_metric_total.
		sel = fmt.Sprintf(`{__name__=~"%s(_total)?"}`, m.name)
	}
	return fmt.Sprintf("sum by (%s) (increase(%s[%ds]))", strings.Join(m.labels, ", "), sel, seconds)
}

// rows is how much a counter grew, by all of its labels.
type rows struct {
	metric *counterMetric
	sums   map[string]float64 // the label values joined with sep
}

// where is the label values rows must have.
type where map[string]string

func (f Filter) where() where {
	w := where{}
	for label, v := range map[string]string{LabelTeam: f.Team, LabelModel: f.Model, LabelKey: f.Key} {
		if v != "" {
			w[label] = v
		}
	}
	return w
}

func (w where) and(label, value string) where {
	out := where{label: value}
	for k, v := range w {
		out[k] = v
	}
	return out
}

// each calls fn with the labels of every row that matches.
func (r rows) each(w where, fn func(labels map[string]string, v float64)) {
	for key, v := range r.sums {
		values := strings.Split(key, sep)
		labels := make(map[string]string, len(values))
		ok := true
		for i, name := range r.metric.labels {
			labels[name] = values[i]
			if want, set := w[name]; set && want != values[i] {
				ok = false
				break
			}
		}
		if ok {
			fn(labels, v)
		}
	}
}

// total is the sum of the rows that match, nil when there are none.
func (r rows) total(w where) *float64 {
	var sum *float64
	r.each(w, func(_ map[string]string, v float64) {
		if sum == nil {
			sum = ptr(0)
		}
		*sum += v
	})
	return sum
}

// by sums the rows that match per value of a label. Rows without the label
// count under "".
func (r rows) by(label string, w where) map[string]float64 {
	out := map[string]float64{}
	r.each(w, func(labels map[string]string, v float64) { out[labels[label]] += v })
	return out
}

// quantiles estimates a quantile per value of a label from the buckets of a
// histogram, as histogram_quantile does.
func (r rows) quantiles(q float64, label string, w where) map[string]float64 {
	buckets := map[string]map[float64]float64{}
	r.each(w, func(labels map[string]string, v float64) {
		le, err := strconv.ParseFloat(labels["le"], 64)
		if err != nil {
			return
		}
		if buckets[labels[label]] == nil {
			buckets[labels[label]] = map[float64]float64{}
		}
		buckets[labels[label]][le] += v
	})
	out := map[string]float64{}
	for name, b := range buckets {
		if v, ok := bucketQuantile(q, b); ok {
			out[name] = v
		}
	}
	return out
}

func bucketQuantile(q float64, buckets map[float64]float64) (float64, bool) {
	les := make([]float64, 0, len(buckets))
	for le := range buckets {
		les = append(les, le)
	}
	sort.Float64s(les)
	if len(les) < 2 || !math.IsInf(les[len(les)-1], 1) {
		return 0, false
	}
	// increase() extrapolates each bucket on its own, so one can end up a
	// little below the one before.
	counts := make([]float64, len(les))
	highest := 0.0
	for i, le := range les {
		highest = max(highest, buckets[le])
		counts[i] = highest
	}
	if highest <= 0 {
		return 0, false
	}
	rank := q * highest
	i := sort.Search(len(les)-1, func(i int) bool { return counts[i] >= rank })
	if i == len(les)-1 {
		return les[i-1], true
	}
	lower, below := 0.0, 0.0
	if i > 0 {
		lower, below = les[i-1], counts[i-1]
	} else if les[0] <= 0 {
		return les[0], true
	}
	if counts[i] == below {
		return les[i], true
	}
	return lower + (les[i]-lower)*(rank-below)/(counts[i]-below), true
}

// Counters reads how much the LiteLLM counters grew, a UTC day at a time, and
// keeps the days that are over. Asked for a month at once, a busy gateway's
// Prometheus reads hundreds of millions of samples per panel and gives up.
type Counters struct {
	q   Querier
	sem chan struct{}

	mu    sync.Mutex
	parts map[partKey]*part
}

type partKey struct {
	metric     string
	start, end int64
}

type part struct {
	done    chan struct{} // closed when sums or err is set
	sums    map[string]float64
	err     error
	expires time.Time
}

// errGivenUp is for a query that never started: nobody waited for it any more.
var errGivenUp = errors.New("given up")

// NewCounters reads from q.
func NewCounters(q Querier) *Counters {
	return &Counters{q: q, sem: make(chan struct{}, parallelism), parts: map[partKey]*part{}}
}

// instant runs a query that is not a counter, in turn with the others.
func (c *Counters) instant(ctx context.Context, query string, at time.Time) ([]Sample, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
		return c.q.Query(ctx, query, at)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// part returns the growth from start to end, reading it once however many ask.
func (c *Counters) part(ctx context.Context, m *counterMetric, start, end time.Time) (map[string]float64, error) {
	key := partKey{m.name, start.Unix(), end.Unix()}
	for {
		c.mu.Lock()
		p := c.parts[key]
		if p == nil {
			now := time.Now()
			for k, old := range c.parts {
				if !old.expires.IsZero() && now.After(old.expires) {
					delete(c.parts, k)
				}
			}
			p = &part{done: make(chan struct{})}
			c.parts[key] = p
			go c.read(ctx, key, p, m, start, end)
		}
		c.mu.Unlock()
		select {
		case <-p.done:
			if errors.Is(p.err, errGivenUp) && ctx.Err() == nil {
				continue // who asked first left; it is our turn
			}
			return p.sums, p.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// read runs one query. It waits for its turn only while ctx lasts, but once
// it runs it ends, so that a page that was closed did not cost a query for
// nothing.
func (c *Counters) read(ctx context.Context, key partKey, p *part, m *counterMetric, start, end time.Time) {
	var samples []Sample
	err := errGivenUp
	select {
	case c.sem <- struct{}{}:
		if ctx.Err() == nil {
			run, cancel := context.WithTimeout(context.WithoutCancel(ctx), queryTimeout)
			samples, err = c.q.Query(run, m.query(max(60, int64(end.Sub(start).Seconds()))), end)
			cancel()
		}
		<-c.sem
	case <-ctx.Done():
	}
	sums := make(map[string]float64, len(samples))
	values := make([]string, len(m.labels))
	for _, s := range samples {
		for i, l := range m.labels {
			values[i] = s.Metric[l]
		}
		sums[strings.Join(values, sep)] += s.Value
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p.sums, p.err = sums, err
	now := time.Now()
	switch {
	case err != nil:
		delete(c.parts, key)
	case end.Sub(start) == day && now.After(end.Add(settled)):
		p.expires = now.Add(dayTTL)
	default:
		p.expires = now.Add(openTTL)
	}
	close(p.done)
}

// dayRows is the growth on one UTC day, or on the part of it in the window.
type dayRows struct {
	start time.Time
	rows
}

// days reads the growth between two moments, cut at every midnight (UTC).
func (c *Counters) days(ctx context.Context, m *counterMetric, from, to time.Time) ([]dayRows, error) {
	ctx, cancel := context.WithCancel(ctx) // the first error ends the rest
	defer cancel()
	var out []dayRows
	var wg sync.WaitGroup
	var once sync.Once
	var failed error
	type span struct{ start, end time.Time }
	var spans []span
	for start := from; start.Before(to); {
		end := midnight(start).Add(day)
		if end.After(to) {
			end = to
		}
		spans = append(spans, span{start, end})
		start = end
	}
	out = make([]dayRows, len(spans))
	for i, s := range spans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sums, err := c.part(ctx, m, s.start, s.end)
			if err != nil {
				once.Do(func() { failed = err; cancel() })
				return
			}
			out[i] = dayRows{start: s.start, rows: rows{metric: m, sums: sums}}
		}()
	}
	wg.Wait()
	if failed != nil {
		return nil, failed
	}
	return out, nil
}

// add sums days.
func add(m *counterMetric, days []dayRows) rows {
	r := rows{metric: m, sums: map[string]float64{}}
	for _, d := range days {
		for k, v := range d.sums {
			r.sums[k] += v
		}
	}
	return r
}

// window is the filter's window in steps, so that people who look at the same
// time, and one who looks again, share what was read.
func (f Filter) window(now time.Time) Window {
	w := f.Resolve(now.Truncate(toStep))
	if f.Range == "7d" || f.Range == "30d" {
		w.From = w.From.Truncate(time.Hour)
	}
	if !w.To.After(w.From) { // the first minutes of a month
		w.To = now.UTC()
	}
	return w
}
