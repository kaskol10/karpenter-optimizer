package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/usage"
)

func TestPriceModels(t *testing.T) {
	t.Parallel()
	pod := func(ns, model string, perHour float64) llmhealth.PodHealth {
		p := llmhealth.PodHealth{Namespace: ns, Model: model}
		if perHour > 0 {
			p.Cost = &llmhealth.ReplicaCost{CostPerHour: perHour, Currency: "EUR"}
		}
		return p
	}
	pods := []llmhealth.PodHealth{pod("llm", "big", 2), pod("llm", "big", 4), pod("llm", "small", 1), pod("llm", "small", 0), pod("llm", "quiet", 1), pod("llm", "new", 1)}
	week := func(ns, model string, hours, in, out float64) usage.ModelTokens {
		return usage.ModelTokens{Namespace: ns, Model: model, ReplicaHours: hours, InputTokens: in, OutputTokens: out}
	}
	got := priceModels([]usage.ModelTokens{
		week("llm", "big", 100, 900e6, 100e6), week("other", "big", 100, 1e6, 0), week("llm", "small", 10, 1e6, 0),
		week("llm", "quiet", 10, 0, 0), week("llm", "new", 0.5, 1e6, 0), week("llm", "gone", 10, 1e6, 0),
	}, pods)
	if len(got) != 3 {
		t.Fatalf("priceModels() = %+v", got)
	}
	if b := got[0]; b.Cost != 300 || b.CostPerMTok != 0.3 || b.Currency != "EUR" {
		t.Errorf("big = %+v", b)
	}
	if s := got[1]; s.Model != "small" || s.Cost != 0 || s.CostPerMTok != 0 {
		t.Errorf("a replica without a price: %+v", s)
	}
	if q := got[2]; q.Cost != 10 || q.CostPerMTok != 0 {
		t.Errorf("a model without tokens: %+v", q)
	}
}

func TestPriceModelsByWeights(t *testing.T) {
	t.Parallel()
	pod := func(ns, name, model string) llmhealth.PodHealth {
		return llmhealth.PodHealth{Namespace: ns, Name: name, Model: model, Cost: &llmhealth.ReplicaCost{CostPerHour: 2, Currency: "EUR"}}
	}
	week := []usage.ModelTokens{{Namespace: "llm", Model: "example/video-weights", Weights: true, ReplicaHours: 40, Requests: 160, Pods: []string{"video-7d9f-aaaaa", "single"}}}
	got := priceModels(week, []llmhealth.PodHealth{pod("other", "video-7d9f-aaaaa", "x"), pod("llm", "chat-1", "chat"), pod("llm", "video-7d9f-bbbbb", "video")})
	if len(got) != 1 || got[0].Model != "video" || got[0].Cost != 80 {
		t.Fatalf("priceModels() = %+v", got)
	}
	wantAll(t, modelUsageText(got, "$", ""), "- video: no tokens in 160 requests over 40 replica hours, about $80.00, $0.50 per request\n")
	if got := priceModels(week, []llmhealth.PodHealth{pod("llm", "single", "one")}); len(got) != 1 {
		t.Errorf("a pod without a set: %+v", got)
	}
	if got := priceModels(week, []llmhealth.PodHealth{pod("llm", "another", "one"), pod("llm", "video-7d9f-bbbbb", "")}); len(got) != 0 {
		t.Errorf("no pod of it: %+v", got)
	}
}

func TestModelUsageText(t *testing.T) {
	t.Parallel()
	models := []ModelUsage{
		{ModelTokens: usage.ModelTokens{Model: "Example-70B", ReplicaHours: 82, InputTokens: 1.2e9, CachedTokens: 0.6e9, OutputTokens: 5e6, Requests: 12000}, Cost: 220, CostPerMTok: 0.042},
		{ModelTokens: usage.ModelTokens{Model: "quiet", ReplicaHours: 40}, Cost: 26},
	}
	text := modelUsageText(models, "$", "")
	wantAll(t, text, "In the last 7 days", "- Example-70B: 1.20 billion input and 5.0 million output tokens (50% of the input from its prefix cache) in 12000 requests over 82 replica hours, about $220.00, $0.042 per million tokens",
		"- quiet: 0 input and 0 output tokens in 0 requests over 40 replica hours, about $26.00\n")
	if modelUsageText(models, "$", "nope") != "" {
		t.Error("the filter let a model through")
	}
}

type fakeModelTokens struct{ err error }

func (f fakeModelTokens) ModelTokens(context.Context) ([]usage.ModelTokens, error) {
	return []usage.ModelTokens{{Namespace: "llm", Model: "big", ReplicaHours: 2}}, f.err
}

func TestModelTokenHistory(t *testing.T) {
	t.Parallel()
	pods := []llmhealth.PodHealth{{Namespace: "llm", Model: "big"}}
	s := &Server{}
	if models, loading := s.modelUsage(pods); len(models) != 0 || loading {
		t.Error("without Prometheus there is nothing to wait for")
	}
	h := &modelTokenHistory{reader: fakeModelTokens{}, running: true}
	s.modelTokens = h
	if _, loading := s.modelUsage(nil); loading {
		t.Error("a cluster without model servers has nothing to load")
	}
	if _, loading := s.modelUsage(pods); !loading {
		t.Error("the first reading must say it is loading")
	}
	h.load()
	if models, loading := s.modelUsage(pods); len(models) != 1 || loading {
		t.Errorf("after reading: %+v, loading %v", models, loading)
	}
	h.reader = fakeModelTokens{err: errors.New("down")}
	h.load()
	if models, _ := h.get(time.Now()); len(models) != 1 {
		t.Error("a failed reading dropped what was known")
	}
}
