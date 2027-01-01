package api

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/recommender"
)

type rightSizeArgs struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"Only this namespace. Leave out for the whole cluster."`
	Workload  string `json:"workload,omitempty" jsonschema:"Only workloads with exactly this name"`
}

func (s *Server) mcpRightSize(ctx context.Context, in rightSizeArgs) (string, error) {
	report, err := s.requestReport(ctx)
	if err != nil {
		return "", err
	}
	return rightSizeText(report, strings.TrimSpace(in.Namespace), strings.TrimSpace(in.Workload), recommender.CurrencySymbol(s.config), s.link), nil
}

func rightSizeText(r *RequestReport, namespace, workload, currency string, link func(string) string) string {
	money := func(v float64) string { return moneyText(currency, v) }
	var b strings.Builder
	if r.Loading {
		b.WriteString("The days of use are still being read, and the suggestions can change a lot. Ask again in a few minutes.\n")
	}
	for _, note := range r.Notes {
		b.WriteString(note + "\n")
	}
	if r.Days == 0 {
		b.WriteString("There is no whole day of measured use to suggest requests from.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "From %s of measured use.", count(r.Days, "whole day"))
	if r.Days < usageDaysFirst {
		b.WriteString(" That is less than a week, so a busier day may be missing.")
	}
	b.WriteString("\n")

	var much, little []WorkloadFit
	elsewhere := map[string]bool{}
	for _, w := range r.Workloads {
		switch {
		case (namespace != "" && w.Namespace != namespace) || (workload != "" && w.Name != workload):
			elsewhere[w.Namespace] = true
		case w.Lower:
			much = append(much, w)
		default:
			little = append(little, w)
		}
	}
	// The report has them by name. A core weighs as much as 4 GiB, about what they cost.
	// What ran out of memory comes first.
	missing := func(w WorkloadFit) float64 {
		size := w.CPUChange + w.MemoryChange/4
		for _, c := range w.Containers {
			if c.OOMKilled && c.Memory.Limit > 0 {
				return size + 1e6
			}
		}
		return size
	}
	sort.SliceStable(little, func(i, j int) bool { return missing(little[i]) > missing(little[j]) })
	if namespace == "" && workload == "" {
		fmt.Fprintf(&b, "Workloads: %d ask for more than they need, %d only for too little, %d for about what they need, and %d have no whole day of use yet.\n", len(much), len(little), r.Fitting, r.TooNew)
		if r.Less != (RequestSum{}) || r.More != (RequestSum{}) {
			fmt.Fprintf(&b, "All the suggestions together take %.1f cores and %.1f GiB from containers that request too much, and give %.1f cores and %.1f GiB to those that request too little.\n", r.Less.CPU, r.Less.Memory, r.More.CPU, r.More.Memory)
		}
	} else if len(much)+len(little) == 0 {
		fmt.Fprintf(&b, "Nothing to change was found for %s. What is there asks for about what it needs, is too new to tell or only runs as jobs, or the name is wrong.\n", joinFilled([]string{namespace, workload}, "/"))
		if len(elsewhere) > 0 {
			fmt.Fprintf(&b, "Namespaces with something to change: %s.\n", names(sortedKeysOf(elsewhere)))
		}
	}
	fitList(&b, "Can ask for less, the most expensive room first:", much, money)
	fitList(&b, "Ask for less than they use, and can be slowed down or evicted when their node is full, or ran out of memory. Those first, then the largest gap:", little, money)

	if more := r.SpareAfter.Nodes - r.SpareNow.Nodes; more > 0 {
		fmt.Fprintf(&b, "With all the suggestions of the cluster, %s could go, for about %s a month. That is an estimate from requests.\n", count(more, "more node"), money(r.SpareAfter.CostPerMonth-r.SpareNow.CostPerMonth))
	} else if more < 0 {
		fmt.Fprintf(&b, "By the requests of today the pods of %s fit on the others, but with requests that fit the measured use %s: do not make the cluster smaller before the requests that are too low are raised.\n", count(r.SpareNow.Nodes, "node"), goText(r.SpareAfter.Nodes))
	} else {
		b.WriteString("With all the suggestions of the cluster no more nodes could go: they only make room for other pods.\n")
	}
	if r.NewNodes > 0 {
		fmt.Fprintf(&b, "Nodes that started in the last 24 hours are left out of the nodes that could go, as they may leave by themselves: %d.\n", r.NewNodes)
	}
	for _, p := range r.Pools {
		fmt.Fprintf(&b, "%s That would save about %s a month, estimated.", p.text(), money(p.SavePerMonth))
		if p.AlreadyPerMonth >= minSaving {
			fmt.Fprintf(&b, " %s of it needs no other requests.", money(p.AlreadyPerMonth))
		}
		b.WriteString("\n")
	}
	if strings.Contains(b.String(), ", the same in ") {
		b.WriteString("What is the same in several namespaces has the same requests there, and the suggestion fits the one that uses the most. If one chart installs them all it is one change: look first if it also runs in a namespace where it needs what it requests.\n")
	}
	b.WriteString("Used is measured: for CPU the p95 of the busiest day, for memory the highest reading, of the pod that uses the most. Suggested is that plus 20%, never above the limit.\n" +
		"The room is worth what its part of the node costs. It is only saved when a node goes. An autoscaler that compares use with requests adds pods sooner when requests are smaller.\n")
	fmt.Fprintf(&b, "See them: %s\n", link("/optimize/requests"))
	return b.String()
}

func fitList(b *strings.Builder, head string, list []WorkloadFit, money func(float64) string) {
	if len(list) == 0 {
		return
	}
	b.WriteString(head + "\n")
	rows, shown := alikeFits(list), 0
	for i, w := range rows {
		if i == mcpMaxLines {
			fmt.Fprintf(b, "...and %s more: ask for one namespace to see them\n", count(len(list)-shown, "workload"))
			break
		}
		shown += len(w.in)
		upTo := ""
		if len(w.in) == 1 {
			fmt.Fprintf(b, "- %s/%s, %s", w.Namespace, w.Name, count(w.Pods, "pod"))
		} else {
			upTo = "up to "
			fmt.Fprintf(b, "- %s, the same in %d namespaces (%s), %s", w.Name, len(w.in), names(w.in), count(w.Pods, "pod"))
		}
		if w.RoomPerMonth > 0 {
			fmt.Fprintf(b, ", gives back room worth %s%s a month", upTo, money(w.RoomPerMonth))
		}
		b.WriteString("\n")
		for _, c := range w.Containers {
			var parts []string
			for _, x := range []struct {
				name string
				fit  ResourceFit
				text func(float64) string
			}{{"cpu", c.CPU, milliCores}, {"memory", c.Memory, mebibytes}} {
				if x.fit.Suggested != x.fit.Request {
					parts = append(parts, fmt.Sprintf("%s request %s to %s (used %s)", x.name, x.text(x.fit.Request), x.text(x.fit.Suggested), x.text(x.fit.Used)))
				}
			}
			switch limit := c.Memory.Limit; {
			case c.OOMKilled && limit > 0:
				parts = append(parts, fmt.Sprintf("it ran out of memory with a limit of %s, so what it needs is not known: raise the limit first", mebibytes(limit)))
			case c.OOMKilled:
				parts = append(parts, "it ran out of memory")
			case c.NearLimit:
				parts = append(parts, fmt.Sprintf("its memory came to %s of its limit of %s, part of which can be file cache", mebibytes(c.Memory.Used), mebibytes(limit)))
			}
			if len(parts) == 0 {
				continue
			}
			fmt.Fprintf(b, "  %s: %s\n", c.Name, strings.Join(parts, ", "))
		}
	}
}

// alikeFit is a workload with the namespaces it stands for.
type alikeFit struct {
	WorkloadFit
	in []string
}

// alikeFits makes one of the same workload in several namespaces, when it has
// the same requests in each: mostly one chart, so one change. What it suggests
// fits the one that uses the most. The most room comes first; without room the
// order of the list stays.
func alikeFits(list []WorkloadFit) []alikeFit {
	var out []alikeFit
	at := map[string]int{}
	for _, w := range list {
		key := w.Name + "/" + w.Type
		for _, c := range w.Containers {
			key += fmt.Sprintf("|%s %v %v %v %v", c.Name, c.CPU.Request, c.CPU.Limit, c.Memory.Request, c.Memory.Limit)
		}
		i, known := at[key]
		if !known {
			at[key] = len(out)
			w.Containers = slices.Clone(w.Containers) // the report is shared
			out = append(out, alikeFit{WorkloadFit: w, in: []string{w.Namespace}})
			continue
		}
		x := &out[i]
		x.in = append(x.in, w.Namespace)
		x.Pods += w.Pods
		x.RoomPerMonth += w.RoomPerMonth
		for j, c := range w.Containers {
			have := &x.Containers[j]
			have.OOMKilled = have.OOMKilled || c.OOMKilled
			for _, r := range []struct {
				have *ResourceFit
				fit  ResourceFit
			}{{&have.CPU, c.CPU}, {&have.Memory, c.Memory}} {
				r.have.Used, r.have.Suggested = max(r.have.Used, r.fit.Used), max(r.have.Suggested, r.fit.Suggested)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].RoomPerMonth > out[j].RoomPerMonth })
	return out
}

// milliCores and mebibytes write a request the way a manifest does.
func milliCores(cores float64) string {
	if cores == 0 {
		return "none"
	}
	return fmt.Sprintf("%.0fm", math.Ceil(cores*1000-1e-6))
}

func mebibytes(gib float64) string {
	if gib == 0 {
		return "none"
	}
	return fmt.Sprintf("%.0fMi", math.Ceil(gib*1024-1e-6))
}
