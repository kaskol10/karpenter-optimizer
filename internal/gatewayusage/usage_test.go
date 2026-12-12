package gatewayusage

import (
	"math"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
)

const exposition = `
litellm_input_tokens_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="qwen"} 1000
litellm_input_tokens_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="glm"} 200
litellm_input_tokens_metric_created{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="qwen"} 1.7e9
litellm_input_cached_tokens_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="qwen"} 700
litellm_output_tokens_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="qwen"} 90
litellm_proxy_total_requests_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",status_code="200"} 9
litellm_proxy_total_requests_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",status_code="429"} 1
litellm_proxy_failed_requests_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat"} 1
litellm_spend_metric_total{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",model="qwen"} 0.5
litellm_input_tokens_metric_total{team_alias="acme",api_key_alias="k2",requested_model="eu/ocr",model="ovis"} 50
litellm_spend_metric_total{team_alias="None",api_key_alias="None",requested_model="None",model="gpt"} 0.25
litellm_llm_api_time_to_first_token_metric_bucket{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",le="0.5"} 6
litellm_llm_api_time_to_first_token_metric_bucket{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",le="2.0"} 9
litellm_llm_api_time_to_first_token_metric_bucket{team_alias="acme",api_key_alias="k1",requested_model="eu/chat",le="+Inf"} 10
litellm_llm_api_time_to_first_token_metric_count{team_alias="acme",api_key_alias="k1",requested_model="eu/chat"} 10
`

var k1 = Key{Team: "acme", APIKey: "k1", Model: "eu/chat"}

func TestExtract(t *testing.T) {
	s := Extract(llmhealth.ParsePrometheus(exposition))
	got := s.Counters[k1]
	// Input sums both deployments behind the alias; _created lines are ignored.
	want := Counters{Input: 1200, Cached: 700, Output: 90, Requests: 10, Failed: 1, Spend: 0.5}
	if got != want {
		t.Fatalf("k1 counters = %+v, want %+v", got, want)
	}
	if c := s.Counters[Key{Team: "acme", APIKey: "k2", Model: "eu/ocr"}]; c.Input != 50 {
		t.Fatalf("k2 = %+v", c)
	}
	// "None" labels are empty, and a missing requested model falls back to
	// the deployment's model.
	if c := s.Counters[Key{Model: "gpt"}]; c.Spend != 0.25 {
		t.Fatalf("unattributed spend = %+v in %+v", c, s.Counters)
	}
	b := s.TTFT[k1]
	if b[0.5] != 6 || b[2] != 9 || b[InfLe] != 10 || len(b) != 3 {
		t.Fatalf("ttft buckets = %v", b)
	}
}

func TestDiff(t *testing.T) {
	ts := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	cur := Snapshot{
		Counters: map[Key]Counters{k1: {Input: 150, Cached: 100, Requests: 3, Spend: 0.2}},
		TTFT:     map[Key]Buckets{k1: {0.5: 2, InfLe: 3}},
	}

	if d := Diff(nil, cur, ts); d != nil {
		t.Fatalf("first scrape must only baseline, got %+v", d)
	}

	// A series that is new since the previous scrape counts in full.
	d := Diff(&Snapshot{}, cur, ts)
	if len(d) != 1 || d[0].Counters != cur.Counters[k1] || d[0].TTFT[InfLe] != 3 {
		t.Fatalf("new series = %+v", d)
	}

	prev := Snapshot{
		Counters: map[Key]Counters{k1: {Input: 100, Cached: 80, Requests: 2, Spend: 0.1}},
		TTFT:     map[Key]Buckets{k1: {0.5: 2, InfLe: 2}},
	}
	d = Diff(&prev, cur, ts)
	if len(d) != 1 {
		t.Fatalf("deltas = %+v", d)
	}
	if c := d[0].Counters; c.Input != 50 || c.Cached != 20 || c.Requests != 1 || math.Abs(c.Spend-0.1) > 1e-9 {
		t.Fatalf("delta counters = %+v", c)
	}
	// Only the bucket that moved is recorded.
	if len(d[0].TTFT) != 1 || d[0].TTFT[InfLe] != 1 {
		t.Fatalf("delta ttft = %v", d[0].TTFT)
	}

	// Unchanged counters produce nothing.
	if d := Diff(&cur, cur, ts); len(d) != 0 {
		t.Fatalf("unchanged = %+v", d)
	}

	// A restarted replica begins again from zero: its current value is new.
	restarted := Snapshot{
		Counters: map[Key]Counters{k1: {Input: 30, Requests: 1}},
		TTFT:     map[Key]Buckets{k1: {0.5: 1, InfLe: 1}},
	}
	d = Diff(&cur, restarted, ts)
	if len(d) != 1 || d[0].Input != 30 || d[0].Requests != 1 || d[0].Cached != 0 {
		t.Fatalf("after restart = %+v", d)
	}
	if d[0].TTFT[0.5] != 1 || d[0].TTFT[InfLe] != 1 {
		t.Fatalf("ttft after restart = %v", d[0].TTFT)
	}
}

func TestQuantileAndShare(t *testing.T) {
	b := Buckets{0.5: 50, 1: 80, 2: 95, 5: 99, InfLe: 100}
	if v, ok := Quantile(b, 0.5); !ok || v != 0.5 {
		t.Fatalf("p50 = %v %v", v, ok)
	}
	// p95 sits exactly on the 2s bound; p90 is two thirds into (1, 2].
	if v, _ := Quantile(b, 0.95); math.Abs(v-2) > 1e-9 {
		t.Fatalf("p95 = %v", v)
	}
	if v, _ := Quantile(b, 0.90); math.Abs(v-(1+2.0/3)) > 1e-9 {
		t.Fatalf("p90 = %v", v)
	}
	// In the +Inf bucket: the largest finite bound.
	if v, _ := Quantile(b, 0.999); v != 5 {
		t.Fatalf("p99.9 = %v", v)
	}
	if s, ok := ShareWithin(b, 2); !ok || s != 0.95 {
		t.Fatalf("within 2s = %v %v", s, ok)
	}
	if s, _ := ShareWithin(b, 1.5); math.Abs(s-0.875) > 1e-9 {
		t.Fatalf("within 1.5s = %v", s)
	}
	if s, _ := ShareWithin(b, 60); s != 0.99 {
		t.Fatalf("within 60s = %v", s)
	}
	if _, ok := Quantile(nil, 0.5); ok {
		t.Fatal("empty histogram must not report a quantile")
	}
	if _, ok := ShareWithin(Buckets{InfLe: 0}, 2); ok {
		t.Fatal("histogram with no observations must not report a share")
	}
}

func TestPrices(t *testing.T) {
	prices, err := ParsePrices([]byte(`
model_list:
  - model_name: eu/chat
    litellm_params: {model: hosted_vllm/qwen, api_key: secret}
    model_info:
      input_cost_per_token: 0.00000006
      output_cost_per_token: 0.00000036
      cache_read_input_token_cost: 0.000000003
  - model_name: eu/ocr
    model_info: {input_cost_per_token: 0.00000014, output_cost_per_token: 0.0000008}
  - model_name: eu/speech-to-text
    model_info: {mode: audio_transcription, input_cost_per_second: 0.0000075}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(prices) != 2 {
		t.Fatalf("prices = %+v", prices)
	}
	if p := prices["eu/chat"]; p.Input != 6e-8 || p.CachedInput != 3e-9 || p.Output != 3.6e-7 {
		t.Fatalf("eu/chat = %+v", p)
	}
	// No cache price: cached input costs the same as input.
	if p := prices["eu/ocr"]; p.CachedInput != p.Input {
		t.Fatalf("eu/ocr = %+v", p)
	}

	deltas := []Delta{
		{Key: k1, Counters: Counters{Cached: 1e6, Spend: 1}},
		{Key: Key{Model: "eu/ocr"}, Counters: Counters{Cached: 1e6, Spend: 1}},
		{Key: Key{Model: "unknown"}, Counters: Counters{Cached: 1e6, Spend: 1}},
	}
	ApplyPrices(deltas, prices)
	if got := deltas[0].SpendNoCache; math.Abs(got-(1+0.057)) > 1e-9 {
		t.Fatalf("eu/chat no-cache spend = %v", got)
	}
	if deltas[1].SpendNoCache != 1 || deltas[2].SpendNoCache != 1 {
		t.Fatalf("models without a cheaper cache price keep their spend: %+v", deltas[1:])
	}
}

func TestMemStoreAndReport(t *testing.T) {
	m := NewMemStore(40 * 24 * time.Hour)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	m.SetNow(func() time.Time { return now })
	day := func(d int) time.Time { return time.Date(2026, 12, d, 23, 59, 0, 0, time.UTC) }
	k2 := Key{Team: "acme", APIKey: "agentic:ana@acme.test:laptop", Model: "eu/chat-fast"}
	other := Key{Team: "globex", APIKey: "k9", Model: "eu/chat"}
	old := Delta{Key: k1, Counters: Counters{Input: 1}, TS: now.Add(-60 * 24 * time.Hour)}
	if err := m.Add([]Delta{
		old,
		{Key: k1, Counters: Counters{Input: 100, Cached: 60, Output: 10, Requests: 2, Spend: 1, SpendNoCache: 1.5}, TTFT: Buckets{0.5: 1, InfLe: 2}, TS: day(12)},
		{Key: k1, Counters: Counters{Input: 50, Cached: 40, Output: 5, Requests: 1, Failed: 1, Spend: 0.5, SpendNoCache: 0.8}, TTFT: Buckets{0.5: 1, InfLe: 1}, TS: day(12)},
		{Key: k2, Counters: Counters{Input: 400, Output: 40, Requests: 4, Spend: 2, SpendNoCache: 2}, TS: day(13)},
		{Key: other, Counters: Counters{Input: 999}, TS: day(13)},
	}); err != nil {
		t.Fatal(err)
	}
	if first, _ := m.FirstDay(); first != "2026-12-12" {
		t.Fatalf("first day = %q (the day past retention must be purged)", first)
	}

	rows, _ := m.Rows(Query{From: "2026-12-01", To: "2026-12-31", Team: "acme"})
	r := Build(rows)
	if r.Totals.Input != 550 || r.Totals.Cached != 100 || r.Totals.UncachedInput != 450 || r.Totals.Requests != 7 || r.Totals.Failed != 1 {
		t.Fatalf("totals = %+v", r.Totals)
	}
	if math.Abs(r.Totals.Spend-3.5) > 1e-9 || math.Abs(r.Totals.SpendNoCache-4.3) > 1e-9 {
		t.Fatalf("spend = %v / %v", r.Totals.Spend, r.Totals.SpendNoCache)
	}
	// Largest first by tokens; days in calendar order.
	if len(r.ByKey) != 2 || r.ByKey[0].Name != k2.APIKey || r.ByKey[1].Name != "k1" {
		t.Fatalf("by key = %+v", r.ByKey)
	}
	if len(r.ByModel) != 2 || r.ByModel[0].Name != "eu/chat-fast" {
		t.Fatalf("by model = %+v", r.ByModel)
	}
	if len(r.ByDay) != 2 || r.ByDay[0].Name != "2026-12-12" || r.ByDay[0].Input != 150 {
		t.Fatalf("by day = %+v", r.ByDay)
	}
	// TTFT: 2 of 3 requests within 0.5s on k1; none recorded for k2.
	if p := r.ByKey[1].TTFTWithin2sPct; p == nil || math.Abs(*p-200.0/3) > 1e-9 {
		t.Fatalf("k1 within 2s = %v", p)
	}
	if r.ByKey[0].TTFTP50Seconds != nil {
		t.Fatalf("k2 has no ttft, got %v", *r.ByKey[0].TTFTP50Seconds)
	}

	// Filters: one key, a key prefix, a model, a day range.
	count := func(q Query) int { rows, _ := m.Rows(q); return len(rows) }
	all := Query{From: "2026-12-01", To: "2026-12-31"}
	if n := count(all); n != 3 {
		t.Fatalf("all rows = %d", n)
	}
	q := all
	q.Keys = []string{"k1"}
	if n := count(q); n != 1 {
		t.Fatalf("key k1 rows = %d", n)
	}
	q = all
	q.KeyPrefix = "agentic:ana@acme.test:"
	if n := count(q); n != 1 {
		t.Fatalf("prefix rows = %d", n)
	}
	q.Keys = []string{"k9"} // keys and prefix are alternatives
	if n := count(q); n != 2 {
		t.Fatalf("key or prefix rows = %d", n)
	}
	q = all
	q.Model = "eu/chat"
	if n := count(q); n != 2 {
		t.Fatalf("model rows = %d", n)
	}
	if n := count(Query{From: "2026-12-13", To: "2026-12-13"}); n != 2 {
		t.Fatalf("one day rows = %d", n)
	}
}
