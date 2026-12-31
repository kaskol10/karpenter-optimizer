package usage

import (
	"context"
	"fmt"
	"slices"
	"sort"
)

// ModelTokenDays is how far back ModelTokens reads.
const ModelTokenDays = 7

// ModelTokens is what the servers (vLLM, SGLang) of one model did.
type ModelTokens struct {
	Namespace string `json:"namespace"`
	Model     string `json:"model"`
	Days      int    `json:"days"` // on which a server ran, days being 24 h back from now
	// ReplicaHours is how long its servers ran, added up, to 5 minutes.
	ReplicaHours float64 `json:"replicaHours"`
	InputTokens  float64 `json:"inputTokens"`
	// CachedTokens are the input tokens the server had in its prefix cache.
	CachedTokens float64 `json:"cachedTokens"`
	OutputTokens float64 `json:"outputTokens"`
	Requests     float64 `json:"requests"`
	// Pods are its servers, those that are gone too.
	Pods []string `json:"-"`
	// Counted says that its servers counted requests on every day they ran:
	// without the counter no requests means nothing.
	Counted bool `json:"-"`
	// Weights says that Model is the name of the weights, as vLLM-Omni counts
	// by, and not the name the model is served under.
	Weights bool `json:"-"`
}

// ModelTokens reads the counters of the model servers over the last days, a
// day at a time, so that Prometheus never holds a week of samples.
func (p *Prometheus) ModelTokens(ctx context.Context) ([]ModelTokens, error) {
	increase := func(names string) string {
		return `sum by (namespace, model_name) (increase({__name__=~"` + names + `"}[1d]%s))`
	}
	type key struct{ namespace, model string }
	models := map[key]*ModelTokens{}
	ran, counted := map[key]map[int]bool{}, map[key]int{} // days
	queries := []struct {
		query string
		add   func(*ModelTokens, float64)
	}{
		// A server has one series per engine and stage: it counts once.
		{`count_over_time((max by (namespace, pod, model_name) ({__name__=~"(vllm|sglang):prompt_tokens_total"}))[1d:5m]%s) / 12`, func(m *ModelTokens, v float64) { m.ReplicaHours += v }},
		{increase("(vllm|sglang):prompt_tokens_total"), func(m *ModelTokens, v float64) { m.InputTokens += v }},
		{increase("vllm:prompt_tokens_cached_total|sglang:cached_tokens_total"), func(m *ModelTokens, v float64) { m.CachedTokens += v }},
		{increase("(vllm|sglang):generation_tokens_total"), func(m *ModelTokens, v float64) { m.OutputTokens += v }},
		{increase("vllm:request_success_total|sglang:num_requests_total"), func(m *ModelTokens, v float64) { m.Requests += v }},
	}
	for ago := range ModelTokenDays {
		offset := ""
		if ago > 0 {
			offset = fmt.Sprintf(" offset %dd", ago)
		}
		for i, q := range queries {
			samples, err := p.query(ctx, fmt.Sprintf(q.query, offset))
			if err != nil {
				return nil, err
			}
			for _, s := range samples {
				k := key{s.Metric["namespace"], s.Metric["model_name"]}
				if k.model == "" || s.Value < 0 {
					continue
				}
				if models[k] == nil {
					models[k] = &ModelTokens{Namespace: k.namespace, Model: k.model}
					ran[k] = map[int]bool{}
				}
				m := models[k]
				q.add(m, s.Value)
				switch i {
				case 0:
					ran[k][ago] = true
					if pod := s.Metric["pod"]; pod != "" && !slices.Contains(m.Pods, pod) {
						m.Pods = append(m.Pods, pod)
					}
				case len(queries) - 1:
					if ran[k][ago] {
						counted[k]++
					}
				}
			}
		}
	}
	omni, err := p.omniModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ModelTokens, 0, len(models)+len(omni))
	for k, m := range models {
		m.Days = len(ran[k])
		m.Counted = m.Days > 0 && counted[k] == m.Days
		sort.Strings(m.Pods)
		omni = withOmni(m, omni)
		out = append(out, *m)
	}
	out = append(out, omni...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}
