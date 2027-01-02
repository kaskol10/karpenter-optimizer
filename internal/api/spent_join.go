package api

import (
	"regexp"
	"slices"
	"strings"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// madeUpName is a name with an ending that Kubernetes or an operator made up:
// five characters, or a hash of eight to ten, of an alphabet without vowels.
var madeUpName = regexp.MustCompile(`^(.+)-([bcdfghjklmnpqrstvwxz2456789]{5}|[bcdfghjklmnpqrstvwxz2456789]{8,10})$`)

// madeUpNames is how many workloads share the rest of their name before they
// are taken for one: app-https and app-http2 are two that someone named.
const madeUpNames = 3

// workloadKinds are the rows with the name of a workload.
var workloadKinds = []string{costhistory.Workload, costhistory.Storage, costhistory.Used, costhistory.Unmeasured, costhistory.Held}

// joinMadeUp puts workloads that got a new name each time they started, such as
// the runners of a CI or the Jobs of a scanner, into one with the name they
// share. Each costs next to nothing and never comes back: only together they
// say what the CI costs.
func joinMadeUp(rows []costhistory.Row) []costhistory.Row {
	type key struct{ namespace, name string }
	names, digits := map[key]map[string]bool{}, map[key]bool{}
	for _, r := range rows {
		if r.Kind != costhistory.Workload {
			continue
		}
		if m := madeUpName.FindStringSubmatch(r.Name); m != nil {
			k := key{r.Namespace, m[1]}
			if names[k] == nil {
				names[k] = map[string]bool{}
			}
			names[k][r.Name] = true
			digits[k] = digits[k] || strings.ContainsAny(m[2], "2456789")
		}
	}
	to := map[key]string{}
	for k, of := range names {
		if len(of) < madeUpNames || !digits[k] {
			continue
		}
		for name := range of {
			to[key{k.namespace, name}] = k.name
		}
	}
	if len(to) == 0 {
		return rows
	}
	type rowKey struct{ day, kind, namespace, name string }
	out, at := make([]costhistory.Row, 0, len(rows)), map[rowKey]int{}
	for _, r := range rows {
		if !slices.Contains(workloadKinds, r.Kind) {
			out = append(out, r)
			continue
		}
		name, pool, held := r.Name, "", false
		if r.Kind == costhistory.Held {
			name, pool, held = strings.Cut(r.Name, "/")
		}
		if joined, ok := to[key{r.Namespace, name}]; ok {
			r.Name = joined
			if held {
				r.Name += "/" + pool
			}
		}
		k := rowKey{r.Day, r.Kind, r.Namespace, r.Name}
		if i, ok := at[k]; ok {
			out[i].Cost += r.Cost
			out[i].Units += r.Units
			continue
		}
		at[k] = len(out)
		out = append(out, r)
	}
	return out
}
