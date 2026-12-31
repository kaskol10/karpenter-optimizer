package api

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/karpenter-optimizer/internal/usage"
)

const (
	// unaskedDays and unaskedHours: a model that was just put there has not
	// had its chance yet.
	unaskedDays  = 3
	unaskedHours = 24.0
	unaskedPart  = "models nobody asks"
)

// modelServers names the model servers (namespace/pod) that run, or that wait
// for a node, such as at night.
func (s *Server) modelServers(ctx context.Context) []string {
	var out []string
	running, _ := s.k8sClient.FindLLMPods(ctx)
	for _, p := range running {
		out = append(out, p.Namespace+"/"+p.Name)
	}
	waiting, _ := s.k8sClient.WaitingLLMPods(ctx)
	for _, p := range waiting {
		out = append(out, p.Namespace+"/"+p.Name)
	}
	return out
}

// heldBy is what a workload costs a month.
type heldBy struct {
	perMonth float64
	// recorded: at the hours it was there on the last whole days, else as if
	// it ran all month.
	recorded bool
	keeps    *NodesToSpare
}

// holdersIn is what each workload of a namespace holds. The recorded days win
// over now: GPU nodes come and go.
func holdersIn(r *CostReport, namespace string) map[string]heldBy {
	out := map[string]heldBy{}
	for _, ns := range r.Namespaces {
		if ns.Name != namespace {
			continue
		}
		for _, w := range ns.Workloads {
			out[w.Name] = heldBy{perMonth: w.CostPerMonth, keeps: w.Keeps}
		}
	}
	if r.Recorded == nil {
		return out
	}
	for _, h := range r.Recorded.Holders {
		if h.Kind == "workload" && h.Namespace == namespace && h.CostPerMonth > 0 {
			out[h.Name] = heldBy{perMonth: h.CostPerMonth, recorded: true, keeps: out[h.Name].keeps}
		}
	}
	return out
}

// workloadNamed finds the workload a pod is of by its name: the pod may be gone.
func workloadNamed(pod string, workloads map[string]heldBy) string {
	best := ""
	for name := range workloads {
		if (pod == name || strings.HasPrefix(pod, name+"-")) && len(name) > len(best) {
			best = name
		}
	}
	return best
}

// unaskedSavings are the models that are loaded, or wait for a node, and that
// nobody sent a request to in the last days. servers are those of now. One
// whose workload or price is not known is left out.
func unaskedSavings(models []usage.ModelTokens, servers []string, r *CostReport, symbol string) []Saving {
	var out []Saving
	for _, m := range models {
		if !m.Counted || m.Requests > 0 || m.InputTokens > 0 || m.OutputTokens > 0 || m.Days < unaskedDays || m.ReplicaHours < unaskedHours {
			continue
		}
		workloads := holdersIn(r, m.Namespace)
		now := map[string]bool{}
		for _, s := range servers {
			if pod, ok := strings.CutPrefix(s, m.Namespace+"/"); ok {
				now[workloadNamed(pod, workloads)] = true
			}
		}
		var names []string
		var held heldBy
		nodes := 0
		for _, pod := range m.Pods {
			name := workloadNamed(pod, workloads)
			if name == "" || !now[name] || slices.Contains(names, name) {
				continue
			}
			names = append(names, name)
			held.perMonth += workloads[name].perMonth
			held.recorded = held.recorded || workloads[name].recorded
			if k := workloads[name].keeps; k != nil {
				nodes += k.Nodes
			}
		}
		if len(names) == 0 {
			continue
		}
		what := fmt.Sprintf("%s%s a month is what it holds", symbol, amount(held.perMonth))
		if held.recorded {
			what += " at the hours it ran on the last recorded days"
		}
		less := what + ". The nodes cost the same without it, until another model takes its room or fewer or smaller nodes are enough."
		if nodes > 0 {
			less = fmt.Sprintf("%s. Without it %s could go today.", what, count(nodes, "node"))
		}
		out = append(out, Saving{
			Kind: "unasked-model", Title: fmt.Sprintf("Nobody asked the model %s anything in %d days", m.Model, usage.ModelTokenDays),
			PerMonth: held.perMonth, UpTo: true,
			How: "Ask who needs it. Stop it if nobody does, or start it only when it is asked for.",
			Mind: []string{
				fmt.Sprintf("Measured: its servers ran %.0f hours in all, on %d of those days, and counted no request and no token.", m.ReplicaHours, m.Days),
				less,
				"A model for something rare, a standby and one that was just announced look the same, and so does a week of holidays.",
			},
			Action: "See the servers", Path: "/inference/serving",
		})
	}
	return out
}
