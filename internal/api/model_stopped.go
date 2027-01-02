package api

import (
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

// StoppedModel is what a model that no server serves now did in the last 7
// days, such as one on a GPU node that is off at night.
type StoppedModel struct {
	usage.ModelTokens
	// Counted is false when a server did not count its requests: none says
	// nothing then.
	Counted bool `json:"counted"`
	// Workloads are those its servers were of, as far as they are recorded.
	Workloads []string `json:"workloads"`
	// Cost is what the cost history has for those workloads in the last 7 UTC
	// days, today included, from CostSince on. 0 when that is not known, or
	// when one of them also served another model.
	Cost      float64 `json:"cost,omitempty"`
	CostSince string  `json:"costSince,omitempty"`
	Currency  string  `json:"currency,omitempty"`
}

// stoppedModels needs to know a server, running or waiting: a cluster without
// any never asks Prometheus for them.
func (s *Server) stoppedModels(pods []llmhealth.PodHealth, waiting []kubernetes.WaitingLLMPod) (models []StoppedModel, loading bool) {
	if len(pods)+len(waiting) == 0 {
		return []StoppedModel{}, false
	}
	now := time.Now().UTC()
	tokens, loading := s.modelTokens.get(now)
	var rows []costhistory.Row
	if s.costHistory != nil && len(tokens) > 0 {
		var err error
		from := now.AddDate(0, 0, 1-usage.ModelTokenDays).Format(costhistory.DayLayout)
		if rows, err = s.costHistory.Rows(from, now.Format(costhistory.DayLayout)); err != nil {
			log.Printf("cost history: what the models cost could not be read: %v", err)
		}
	}
	return listStopped(tokens, pods, rows, recommender.Currency(s.config)), loading
}

func listStopped(tokens []usage.ModelTokens, pods []llmhealth.PodHealth, rows []costhistory.Row, currency string) []StoppedModel {
	type recorded struct {
		cost  float64
		since string
	}
	byNamespace := map[string]map[string]heldBy{} // for workloadNamed
	costs := map[string]recorded{}
	for _, r := range rows {
		if r.Kind != costhistory.Workload {
			continue
		}
		if byNamespace[r.Namespace] == nil {
			byNamespace[r.Namespace] = map[string]heldBy{}
		}
		byNamespace[r.Namespace][r.Name] = heldBy{}
		c := costs[r.Namespace+"/"+r.Name]
		c.cost += r.Cost
		if c.since == "" || r.Day < c.since {
			c.since = r.Day
		}
		costs[r.Namespace+"/"+r.Name] = c
	}
	workloadsOf := func(t usage.ModelTokens) []string {
		names := []string{}
		for _, pod := range t.Pods {
			if name := workloadNamed(pod, byNamespace[t.Namespace]); name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return names
	}
	models := map[string]int{} // by workload
	for _, t := range tokens {
		for _, name := range workloadsOf(t) {
			models[t.Namespace+"/"+name]++
		}
	}
	out := []StoppedModel{}
	for _, t := range tokens {
		if t.ReplicaHours < minModelHours || slices.ContainsFunc(pods, func(p llmhealth.PodHealth) bool { return serves(p, t) }) {
			continue
		}
		m := StoppedModel{ModelTokens: t, Counted: t.Counted, Workloads: workloadsOf(t)}
		for _, name := range m.Workloads {
			key := t.Namespace + "/" + name
			if models[key] > 1 {
				m.Cost, m.CostSince = 0, ""
				break
			}
			m.Cost += costs[key].cost
			if since := costs[key].since; m.CostSince == "" || since < m.CostSince {
				m.CostSince = since
			}
		}
		if m.Cost > 0 {
			m.Currency = currency
		} else {
			m.CostSince = ""
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Cost > out[j].Cost })
	return out
}

// stoppedText is one line per model for an assistant.
func stoppedText(models []StoppedModel, currency, filter string) string {
	var b strings.Builder
	for _, m := range models {
		if filter != "" && !strings.Contains(strings.ToLower(m.Model+" "+strings.Join(m.Workloads, " ")), strings.ToLower(filter)) {
			continue
		}
		fmt.Fprintf(&b, "- %s", m.Model)
		if len(m.Workloads) > 0 {
			fmt.Fprintf(&b, " (%s/%s)", m.Namespace, strings.Join(m.Workloads, ", "))
		}
		switch {
		case m.Requests >= 1:
			fmt.Fprintf(&b, ": %s, %s input and %s output tokens", count(int(math.Round(m.Requests)), "request"), tokenCount(m.InputTokens), tokenCount(m.OutputTokens))
		case m.Counted:
			b.WriteString(": no request")
		default:
			b.WriteString(": requests not counted")
		}
		fmt.Fprintf(&b, " in %.0f replica hours on %s", m.ReplicaHours, count(m.Days, "day"))
		if m.Cost > 0 {
			fmt.Fprintf(&b, ", cost about %s%s since %s", currency, amount(m.Cost), m.CostSince)
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("Models that no server serves now, in the last %d days (requests, tokens and hours measured; cost estimated, from the recorded cost of their workloads):\n%s", usage.ModelTokenDays, b.String())
}
