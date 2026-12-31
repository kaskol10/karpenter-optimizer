package api

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	modelTokensTTL     = 30 * time.Minute
	modelTokensRetry   = 5 * time.Minute
	modelTokensTimeout = 2 * time.Minute
	// minModelHours: before it a price per token says little.
	minModelHours = 1.0
	// fewTokens a request or less: the work is video, images or sound, and a
	// price per token says nothing.
	fewTokens = 10
)

// ModelUsage is what a model did in the last 7 days and what that cost: the
// price of its replicas now, for the hours they ran.
type ModelUsage struct {
	usage.ModelTokens
	// Without a price for every replica the rest is 0.
	Cost        float64 `json:"cost,omitempty"`
	CostPerMTok float64 `json:"costPerMTok,omitempty"` // 0 without tokens
	Currency    string  `json:"currency,omitempty"`
}

type modelTokensReader interface {
	ModelTokens(context.Context) ([]usage.ModelTokens, error)
}

// modelTokenHistory reads the tokens of the model servers in the background.
type modelTokenHistory struct {
	reader modelTokensReader

	mu      sync.Mutex
	models  []usage.ModelTokens
	read    bool
	next    time.Time
	running bool
	err     error
}

// get returns what is known now and starts reading when that is old.
func (h *modelTokenHistory) get(now time.Time) (models []usage.ModelTokens, loading bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running && !now.Before(h.next) {
		h.running = true
		go h.load()
	}
	return h.models, !h.read && h.err == nil
}

func (h *modelTokenHistory) load() {
	ctx, cancel := context.WithTimeout(context.Background(), modelTokensTimeout)
	defer cancel()
	models, err := h.reader.ModelTokens(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running, h.err, h.next = false, err, time.Now().Add(modelTokensTTL)
	if err != nil {
		h.next = time.Now().Add(modelTokensRetry) // what was read before still holds
		return
	}
	h.models, h.read = models, true
}

// modelUsage puts a price on what the models that run now did. A cluster
// without model servers never asks Prometheus for them.
func (s *Server) modelUsage(pods []llmhealth.PodHealth) (models []ModelUsage, loading bool) {
	if len(pods) == 0 {
		return []ModelUsage{}, false
	}
	tokens, loading := s.modelTokens.get(time.Now())
	return priceModels(tokens, pods), loading
}

// serves says whether a server is one of those of t. Counters by the name of
// the weights are matched by pod, or by a pod of the same set: the one that
// runs now may be newer than the last reading.
func serves(p llmhealth.PodHealth, t usage.ModelTokens) bool {
	if p.Namespace != t.Namespace {
		return false
	}
	if !t.Weights {
		return p.Model == t.Model
	}
	set := func(pod string) string { return pod[:max(0, strings.LastIndex(pod, "-"))] }
	return p.Model != "" && slices.ContainsFunc(t.Pods, func(pod string) bool {
		return pod == p.Name || (set(pod) != "" && set(pod) == set(p.Name))
	})
}

func priceModels(tokens []usage.ModelTokens, pods []llmhealth.PodHealth) []ModelUsage {
	out := []ModelUsage{}
	for _, t := range tokens {
		replicas, priced, perHour, currency := 0, 0, 0.0, ""
		for _, p := range pods {
			if !serves(p, t) {
				continue
			}
			replicas++
			t.Model = p.Model
			if p.Cost != nil {
				priced++
				perHour += p.Cost.CostPerHour
				currency = p.Cost.Currency
			}
		}
		if replicas == 0 || t.ReplicaHours < minModelHours {
			continue
		}
		m := ModelUsage{ModelTokens: t}
		if priced == replicas {
			m.Currency = currency
			m.Cost = perHour / float64(replicas) * t.ReplicaHours
			if all := t.InputTokens + t.OutputTokens; all >= 1 {
				m.CostPerMTok = m.Cost / all * 1e6
			}
		}
		out = append(out, m)
	}
	return out
}

// modelUsageText is one line per model for an assistant.
func modelUsageText(models []ModelUsage, currency, filter string) string {
	var b strings.Builder
	for _, m := range models {
		if filter != "" && !strings.Contains(strings.ToLower(m.Model), strings.ToLower(filter)) {
			continue
		}
		fmt.Fprintf(&b, "- %s: ", m.Model)
		if tokens := m.InputTokens + m.OutputTokens; tokens >= 1 || m.Requests < 1 {
			fmt.Fprintf(&b, "%s input and %s output tokens", tokenCount(m.InputTokens), tokenCount(m.OutputTokens))
		} else {
			b.WriteString("no tokens")
		}
		if m.InputTokens >= 1 && m.CachedTokens >= 1 {
			fmt.Fprintf(&b, " (%.0f%% of the input from its prefix cache)", min(100, m.CachedTokens/m.InputTokens*100))
		}
		fmt.Fprintf(&b, " in %.0f requests over %.0f replica hours", m.Requests, m.ReplicaHours)
		if m.Cost > 0 {
			fmt.Fprintf(&b, ", about %s%s", currency, amount(m.Cost))
		}
		if m.Cost > 0 && m.Requests >= 1 && m.InputTokens+m.OutputTokens < fewTokens*m.Requests {
			fmt.Fprintf(&b, ", %s%s per request", currency, smallAmount(m.Cost/m.Requests))
		} else if m.CostPerMTok > 0 {
			fmt.Fprintf(&b, ", %s%s per million tokens", currency, smallAmount(m.CostPerMTok))
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("In the last %d days (tokens and hours measured; cost estimated from the price of its GPU share now):\n%s", usage.ModelTokenDays, b.String())
}

// smallAmount keeps two digits that say something: 0.0042, 0.30, 12.40.
func smallAmount(v float64) string {
	if v > 0 && v < 0.1 {
		return fmt.Sprintf("%.*f", int(math.Ceil(-math.Log10(v)))+1, v)
	}
	return fmt.Sprintf("%.2f", v)
}

func tokenCount(n float64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.2f billion", n/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f million", n/1e6)
	case n >= 1e4:
		return fmt.Sprintf("%.0f thousand", n/1e3)
	}
	return fmt.Sprintf("%.0f", n)
}
