package usage

import (
	"context"
	"fmt"
	"slices"
	"sort"
)

// omniModels is what the servers of vLLM-Omni did: models that make video,
// images or speech. They have counters of their own, by the name of the
// weights. Every finished request is in the latency histogram, which is there
// from the start; the counter of requests only appears with the first one.
func (p *Prometheus) omniModels(ctx context.Context) ([]ModelTokens, error) {
	type key struct{ namespace, model string }
	models := map[key]*ModelTokens{}
	ran, counted := map[key]map[int]bool{}, map[key]map[int]bool{}
	for ago := range ModelTokenDays {
		offset := ""
		if ago > 0 {
			offset = fmt.Sprintf(" offset %dd", ago)
		}
		read := func(query string, add func(key, *ModelTokens, promSample)) (int, error) {
			samples, err := p.query(ctx, fmt.Sprintf(query, offset))
			if err != nil {
				return 0, err
			}
			for _, s := range samples {
				k := key{s.Metric["namespace"], s.Metric["model_name"]}
				if k.model == "" || s.Value < 0 {
					continue
				}
				if models[k] == nil {
					models[k] = &ModelTokens{Namespace: k.namespace, Model: k.model, Weights: true}
					ran[k], counted[k] = map[int]bool{}, map[int]bool{}
				}
				add(k, models[k], s)
			}
			return len(samples), nil
		}
		n, err := read(`count_over_time((max by (namespace, pod, model_name) (vllm_omni:e2e_request_latency_s_count))[1d:5m]%s) / 12`, func(k key, m *ModelTokens, s promSample) {
			m.ReplicaHours += s.Value
			ran[k][ago] = true
			if pod := s.Metric["pod"]; pod != "" && !slices.Contains(m.Pods, pod) {
				m.Pods = append(m.Pods, pod)
			}
		})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue // most clusters have none: one small query a day
		}
		for metric, add := range map[string]func(key, *ModelTokens, promSample){
			"e2e_request_latency_s_count": func(k key, m *ModelTokens, s promSample) {
				m.Requests += s.Value
				counted[k][ago] = true
			},
			"prompt_tokens_total":     func(_ key, m *ModelTokens, s promSample) { m.InputTokens += s.Value },
			"generation_tokens_total": func(_ key, m *ModelTokens, s promSample) { m.OutputTokens += s.Value },
		} {
			if _, err := read(`sum by (namespace, model_name) (increase(vllm_omni:`+metric+`[1d]%s))`, add); err != nil {
				return nil, err
			}
		}
	}
	out := make([]ModelTokens, 0, len(models))
	for k, m := range models {
		m.Days = len(ran[k])
		m.Counted = m.Days > 0 && len(counted[k]) == m.Days
		sort.Strings(m.Pods)
		out = append(out, *m)
	}
	return out, nil
}

// withOmni takes out of omni what the servers of m counted there: a server
// with a language model inside, such as for speech, counts in both places. The
// larger count holds, not the sum.
func withOmni(m *ModelTokens, omni []ModelTokens) []ModelTokens {
	rest := omni[:0]
	for _, o := range omni {
		same := o.Namespace == m.Namespace && slices.ContainsFunc(o.Pods, func(pod string) bool { return slices.Contains(m.Pods, pod) })
		if !same {
			rest = append(rest, o)
			continue
		}
		m.Requests = max(m.Requests, o.Requests)
		m.InputTokens = max(m.InputTokens, o.InputTokens)
		m.OutputTokens = max(m.OutputTokens, o.OutputTokens)
	}
	return rest
}
