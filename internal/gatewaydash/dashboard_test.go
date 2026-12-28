package gatewaydash

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeProm answers a query about a metric with the samples of the rules for
// it: those of the span that ends at "at", or of today (the last span) when a
// rule has no time.
type fakeProm struct {
	rules []rule
	mu    sync.Mutex
	seen  []string
}

type rule struct {
	metric  string
	at      time.Time
	samples []Sample
	err     error
}

func (f *fakeProm) Query(_ context.Context, q string, at time.Time) ([]Sample, error) {
	f.mu.Lock()
	f.seen = append(f.seen, q)
	f.mu.Unlock()
	var out []Sample
	for _, r := range f.rules {
		end := r.at
		if end.IsZero() {
			end = now
		}
		if !strings.Contains(q, r.metric) {
			continue
		}
		if r.err != nil {
			return nil, r.err
		}
		if at.Equal(end) {
			out = append(out, r.samples...)
		}
	}
	return out, nil
}

// row is one series; labels are name, value, name, value...
func row(v float64, labels ...string) Sample {
	m := map[string]string{}
	for i := 0; i < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return Sample{Metric: m, Value: v}
}

// used is a series of team, model and key.
func used(v float64, team, model, key string, more ...string) Sample {
	return row(v, append([]string{LabelTeam, team, LabelModel, model, LabelKey, key}, more...)...)
}

func build(t *testing.T, f *fakeProm, filter Filter) *Dashboard {
	t.Helper()
	d, err := Build(context.Background(), NewCounters(f), filter, now)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func by(label string, kv ...any) []Sample {
	var out []Sample
	for i := 0; i < len(kv); i += 2 {
		out = append(out, Sample{Metric: map[string]string{label: kv[i].(string)}, Value: kv[i+1].(float64)})
	}
	return out
}

var now = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

func TestBuildDashboard(t *testing.T) {
	nov2, nov3 := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	const requests, spend = "litellm_proxy_total_requests_metric", "litellm_spend_metric"
	bucket := func(v float64, le string) Sample { return used(v, "search", "llama", "dev-b", "le", le) }
	f := &fakeProm{rules: []rule{
		{metric: requests, at: nov2, samples: []Sample{used(10, "search", "llama", "dev-a"), used(20, "search", "llama", "dev-b"), used(3, "core", "phi", "dev-z")}},
		{metric: requests, samples: []Sample{used(6, "search", "qwen", "dev-b"), used(4, "search", "qwen", "dev-b", "status_code", "429"), used(1, "search", "qwen", "dev-c"), used(0, "search", "idle", "dev-i")}},
		{metric: "litellm_proxy_failed_requests_metric", at: nov3, samples: []Sample{used(2, "search", "llama", "dev-b"), used(9, "core", "phi", "dev-z")}},
		{metric: spend, at: nov2, samples: []Sample{used(3, "search", "llama", "dev-a"), used(1, "search", "llama", "dev-b")}},
		{metric: spend, at: nov3, samples: []Sample{used(1, "search", "qwen", "dev-b"), used(0, "search", "llama", "dev-b"), used(70, "core", "phi", "dev-z")}},
		{metric: spend, samples: []Sample{used(5, "search", "llama", "dev-b")}},
		{metric: "litellm_total_tokens_metric", samples: []Sample{used(900, "search", "llama", "dev-b")}},
		{metric: "litellm_input_tokens_metric", at: nov2, samples: []Sample{used(500, "search", "llama", "dev-a")}},
		{metric: "litellm_input_tokens_metric", samples: []Sample{used(1000, "search", "llama", "dev-b")}},
		{metric: "litellm_output_tokens_metric", samples: []Sample{used(300, "search", "llama", "dev-b")}},
		{metric: "litellm_input_cached_tokens_metric", err: errors.New("boom")},
		{metric: "litellm_zero_cost_requests", samples: []Sample{used(3, "search", "llama", "dev-b")}},
		{metric: "time_to_first_token", at: nov2, samples: []Sample{bucket(5, "0.2"), bucket(10, "1"), bucket(10, "+Inf")}},
		{metric: "time_to_first_token", samples: []Sample{bucket(5, "0.2"), bucket(10, "1"), bucket(10, "+Inf")}},
		{metric: "litellm_deployment_successful_fallbacks", samples: []Sample{used(7, "search", "llama", "dev-b", "fallback_model", "x")}},
		{metric: "litellm_deployment_failed_fallbacks", samples: []Sample{used(1, "search", "llama", "dev-b", "fallback_model", "x")}},
		{metric: "per_output_token_sum", at: nov2, samples: []Sample{row(1, "model_group", "llama"), row(4, "model_group", ""), row(0, "model_group", "idle")}},
		{metric: "per_output_token_sum", samples: []Sample{row(1, "model_group", "llama")}},
		{metric: "per_output_token_count", samples: []Sample{row(100, "model_group", "llama"), row(3, "model_group", "")}},
		{metric: "litellm_remaining_team_budget_metric", samples: by(LabelTeam, "search", 250.0)},
		{metric: "litellm_team_max_budget_metric", samples: by(LabelTeam, "search", 1000.0)},
		{metric: "litellm_team_budget_remaining_hours_metric", samples: []Sample{row(36)}},
		{metric: "litellm_remaining_api_key_budget_metric", samples: by(LabelKey, "dev-a", 40.0)},
	}}
	d := build(t, f, Filter{Team: "search"})
	if d.Range != "month" || !d.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !d.To.Equal(now) || d.MeasuredSince != nil {
		t.Fatalf("window: %s %v %v %v", d.Range, d.From, d.To, d.MeasuredSince)
	}
	s := d.Summary
	if *s.Spend != 10 || *s.Requests != 41 || *s.Failed != 2 || *s.ActiveDevelopers != 3 || *s.Throttled != 4 || *s.ZeroCost != 3 {
		t.Fatalf("summary: %+v", s)
	}
	if got := *s.ErrorRatePct; got < 4.87 || got > 4.88 {
		t.Fatalf("error rate %v", got)
	}
	if d.Budget == nil || *d.Budget.RemainingShare != 0.25 || *d.Budget.HoursToReset != 36 {
		t.Fatalf("budget: %+v", d.Budget)
	}

	want := "[{2026-11-01 llama 4} {2026-11-02 qwen 1} {2026-11-03 llama 5}]"
	if got := fmt.Sprint(d.SpendByDay); got != want {
		t.Errorf("spend days %s, want %s", got, want)
	}
	if len(d.TokensByDay) != 2 || *d.TokensByDay[0].Input != 500 || d.TokensByDay[0].Cached != nil ||
		*d.TokensByDay[1].Input != 1000 || *d.TokensByDay[1].Output != 300 {
		t.Fatalf("tokens: %+v", d.TokensByDay)
	}

	if len(d.Developers) != 4 || d.Developers[0].Key != "dev-b" || *d.Developers[0].Failed != 2 || *d.Developers[0].Tokens != 900 ||
		*d.Developers[1].BudgetRemaining != 40 || d.Developers[2].Key != "dev-c" || d.Developers[2].Spend != nil {
		t.Fatalf("developers: %+v", d.Developers)
	}
	if got := *d.Developers[0].TTFTP95Seconds; math.Abs(got-0.92) > 1e-9 {
		t.Errorf("p95 %v", got)
	}
	m := d.Models[0]
	if m.Model != "llama" || *m.Requests != 30 || *m.TTFTP50Seconds != 0.2 || *m.Fallbacks != 7 || *m.FailedFallbacks != 1 || d.Models[1].TTFTP50Seconds != nil {
		t.Fatalf("models: %+v", d.Models)
	}
	if len(d.OutputSpeed) != 1 || d.OutputSpeed[0].TokensPerSecond != 50 {
		t.Fatalf("speed: %+v", d.OutputSpeed)
	}
	if strings.Join(d.Options.Teams, ",") != "core,search" || strings.Join(d.Options.Models, ",") != "llama,qwen" || strings.Join(d.Options.Keys, ",") != "dev-a,dev-b,dev-c" {
		t.Fatalf("options: %+v", d.Options)
	}
	if len(d.Errors) != 1 || d.Errors["tokensByDay"] != "boom" {
		t.Fatalf("errors: %v", d.Errors)
	}
}

func TestBuildWithoutTeamOrData(t *testing.T) {
	f := &fakeProm{rules: []rule{{metric: "litellm_proxy_total_requests_metric", samples: []Sample{used(0, "", "", "")}}}}
	d := build(t, f, Filter{Range: "24h"})
	if d.Budget != nil {
		t.Error("budget needs a team")
	}
	if d.Summary.ErrorRatePct != nil || *d.Summary.ActiveDevelopers != 0 || d.Summary.Spend != nil {
		t.Errorf("summary: %+v", d.Summary)
	}
	if d.SpendByDay == nil || d.Developers == nil || d.Models == nil || d.OutputSpeed == nil || d.Errors != nil {
		t.Errorf("empty panels should be empty lists: %+v", d)
	}
	// The first readings are of today: the window starts yesterday.
	if d.MeasuredSince == nil || !d.MeasuredSince.Equal(midnight(now)) {
		t.Errorf("measured since %v", d.MeasuredSince)
	}

	// A team with no budget metrics has no budget block; a zero budget has
	// no share.
	d = build(t, &fakeProm{rules: []rule{{metric: "litellm_team_max_budget_metric", samples: by(LabelTeam, "x", 0.0)}}}, Filter{Team: "x", Range: "7d"})
	if d.Budget == nil || d.Budget.RemainingShare != nil {
		t.Errorf("zero budget: %+v", d.Budget)
	}
	if d = build(t, &fakeProm{}, Filter{Team: "x", Range: "7d"}); d.Budget != nil || d.MeasuredSince != nil {
		t.Errorf("no metrics: %+v", d)
	}
	if _, err := Build(context.Background(), NewCounters(f), Filter{Range: "1y"}, now); err != ErrBadRange {
		t.Errorf("bad range: %v", err)
	}
}

func TestBuildReadsClosedDaysOnce(t *testing.T) {
	f := &fakeProm{}
	c := NewCounters(f)
	read := func(filter Filter, at time.Time) (counters int, queries []string) {
		f.seen = nil
		if _, err := Build(context.Background(), c, filter, at); err != nil {
			t.Fatal(err)
		}
		for _, q := range f.seen {
			if strings.Contains(q, "increase(") {
				counters++
			}
		}
		return counters, f.seen
	}
	metrics := len(panelsOf)
	n, queries := read(Filter{}, now)
	if n != 3*metrics { // two closed days and today
		t.Errorf("%d queries for %d counters", n, metrics)
	}
	if want := `sum by (team_alias, requested_model, api_key_alias) (increase({__name__=~"litellm_spend_metric(_total)?"}[86400s]))`; !strings.Contains(strings.Join(queries, "\n"), want) {
		t.Errorf("no query %s in %v", want, queries)
	}
	if n, _ := read(Filter{Team: "search", Model: "llama", Key: "k"}, now.Add(time.Minute)); n != 0 {
		t.Errorf("%d queries for another filter", n)
	}
	if n, _ := read(Filter{}, now.Add(toStep)); n != metrics {
		t.Errorf("%d queries for the next step, want only today's", n)
	}
}

func TestBuildNamesEveryPanelThatFailed(t *testing.T) {
	d := build(t, &fakeProm{rules: []rule{{metric: "", err: errors.New("down")}}}, Filter{Range: "24h"})
	for _, p := range []string{"summary", "spendByDay", "tokensByDay", "developers", "models", "routes", "outputSpeed", "deployments", "options"} {
		if d.Errors[p] != "down" {
			t.Errorf("%s: %v", p, d.Errors)
		}
	}
}

// slowProm answers when told to.
type slowProm struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *slowProm) Query(ctx context.Context, _ string, _ time.Time) ([]Sample, error) {
	p.calls.Add(1)
	p.started <- struct{}{}
	<-p.release
	return []Sample{used(5, "a", "b", "c")}, ctx.Err()
}

func TestAQueryThatRunsIsNotWasted(t *testing.T) {
	p := &slowProm{started: make(chan struct{}, 1), release: make(chan struct{})}
	c := NewCounters(p)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx, leave := context.WithCancel(context.Background())
	first := make(chan error)
	go func() { _, err := c.part(ctx, mSpend, start, start.Add(day)); first <- err }()
	<-p.started
	leave() // the page is closed
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	close(p.release)
	sums, err := c.part(context.Background(), mSpend, start, start.Add(day))
	if err != nil || len(sums) != 1 || p.calls.Load() != 1 {
		t.Errorf("sums %v, %v after %d queries", sums, err, p.calls.Load())
	}

	d, err := Build(ctx, c, Filter{}, now)
	if err != nil || d.Errors["summary"] == "" {
		t.Errorf("a build nobody waits for: %+v, %v", d, err)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if d, _ := Build(expired, NewCounters(&fakeProm{}), Filter{}, now); !strings.Contains(d.Errors["summary"], "the next refresh goes on") {
		t.Errorf("errors: %v", d.Errors)
	}
}

func TestPartsAreForgotten(t *testing.T) {
	c := NewCounters(&fakeProm{})
	c.parts[partKey{metric: "old"}] = &part{expires: time.Now().Add(-time.Minute)}
	c.parts[partKey{metric: "running"}] = &part{}
	if _, err := c.part(context.Background(), mSpend, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, old := c.parts[partKey{metric: "old"}]; old || len(c.parts) != 2 {
		t.Errorf("parts: %v", c.parts)
	}
}

func TestBucketQuantile(t *testing.T) {
	inf := math.Inf(1)
	for name, x := range map[string]struct {
		q       float64
		buckets map[float64]float64
		want    float64
		ok      bool
	}{
		"between":           {0.5, map[float64]float64{1: 0, 2: 10, inf: 10}, 1.5, true},
		"first bucket":      {0.5, map[float64]float64{1: 10, inf: 10}, 0.5, true},
		"above the last":    {0.95, map[float64]float64{1: 5, 2: 5, inf: 10}, 2, true},
		"a little below":    {0.95, map[float64]float64{1: 10, 2: 9.9, inf: 10}, 0.95, true},
		"zero":              {0, map[float64]float64{1: 0, 2: 1, inf: 1}, 1, true},
		"negative bound":    {0.5, map[float64]float64{-1: 5, inf: 5}, -1, true},
		"nothing":           {0.5, map[float64]float64{1: 0, inf: 0}, 0, false},
		"no infinite bound": {0.5, map[float64]float64{1: 1, 2: 2}, 0, false},
	} {
		if got, ok := bucketQuantile(x.q, x.buckets); ok != x.ok || math.Abs(got-x.want) > 1e-9 {
			t.Errorf("%s: %v %v, want %v", name, got, ok, x.want)
		}
	}
}

func TestDeployments(t *testing.T) {
	dep := func(model, base string, state float64) Sample {
		return row(state, "litellm_model_name", model, "api_base", base, "api_provider", "hosted_vllm")
	}
	f := &fakeProm{rules: []rule{{metric: "litellm_deployment_state", samples: []Sample{
		dep("hosted_vllm/b", "http://b", 0), dep("hosted_vllm/a", "http://a2", 2), dep("hosted_vllm/a", "http://a1", 2), row(1)}}}}
	d := build(t, f, Filter{Model: "llama", Range: "24h"})
	want := "[{hosted_vllm/a http://a1 hosted_vllm 2} {hosted_vllm/a http://a2 hosted_vllm 2} {hosted_vllm/b http://b hosted_vllm 0}]"
	if got := fmt.Sprint(d.Deployments); got != want {
		t.Errorf("deployments %s", got)
	}
}

func TestBuildRoutes(t *testing.T) {
	path := func(team, key, alias, group, dep, base string) map[string]string {
		m := map[string]string{LabelTeam: team, LabelKey: key, LabelModel: alias, "litellm_model_name": dep, "api_base": base, "api_provider": "hosted_vllm"}
		if group != "" {
			m["model_group"] = group
		}
		return m
	}
	f := &fakeProm{rules: []rule{
		{metric: "litellm_deployment_success_responses", samples: []Sample{
			{Metric: path("Backend", "q", "e/9B", "e/9B", "Qwen/9B", "http://a"), Value: 100},
			{Metric: path("Backend", "q", "e/9B", "together/9B", "together/9B", "https://t"), Value: 14},
			{Metric: path("Search", "s", "e/2B", "e/2B", "Qwen/2B", "http://a"), Value: 40},
			{Metric: map[string]string{LabelModel: "no-deployment"}, Value: 5},
		}},
		{metric: "litellm_deployment_failure_responses", samples: []Sample{
			{Metric: path("Backend", "q", "e/9B", "", "Qwen/9B", "http://a"), Value: 3},
			{Metric: path("Data", "d", "e/9B", "", "Qwen/9B", "http://a"), Value: 2},
		}},
		{metric: "litellm_proxy_total_requests_metric", samples: []Sample{used(7, "Backend", "e/9B", "q", "status_code", "429"), used(90, "Search", "e/2B", "s", "status_code", "200")}},
		{metric: "litellm_remaining_team_budget_metric", samples: by(LabelTeam, "Backend", 40.0)},
		{metric: "litellm_team_max_budget_metric", samples: by(LabelTeam, "Backend", 100.0, "Search", 50.0)},
	}}
	d := build(t, f, Filter{Range: "24h"})
	want := []Route{
		{Team: "Backend", Key: "q", Alias: "e/9B", ModelGroup: "e/9B", Deployment: "Qwen/9B", APIBase: "http://a", Provider: "hosted_vllm", Requests: 100, Failures: 3},
		{Team: "Search", Key: "s", Alias: "e/2B", ModelGroup: "e/2B", Deployment: "Qwen/2B", APIBase: "http://a", Provider: "hosted_vllm", Requests: 40},
		{Team: "Backend", Key: "q", Alias: "e/9B", ModelGroup: "together/9B", Deployment: "together/9B", APIBase: "https://t", Provider: "hosted_vllm", Requests: 14},
		{Team: "Data", Key: "d", Alias: "e/9B", Deployment: "Qwen/9B", APIBase: "http://a", Provider: "hosted_vllm", Failures: 2},
	}
	if len(d.Routes) != len(want) {
		t.Fatalf("routes: %+v", d.Routes)
	}
	for i := range want {
		if d.Routes[i] != want[i] {
			t.Errorf("route %d = %+v, want %+v", i, d.Routes[i], want[i])
		}
	}
	if len(d.Teams) != 2 || *d.Teams[0].Throttled != 7 || *d.Teams[0].BudgetRemaining != 40 || *d.Teams[1].BudgetMax != 50 || d.Teams[1].Throttled != nil {
		t.Errorf("teams: %+v", d.Teams)
	}
}
