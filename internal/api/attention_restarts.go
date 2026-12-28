package api

import (
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

const (
	// oomRecent is how long a container killed for lack of memory stays listed:
	// the next peak can be a week away.
	oomRecent = 7 * 24 * time.Hour
	// A container keeps restarting with this many restarts, at least one a day
	// on average, the last one within restartRecent: an old series that ended is
	// no longer a problem, and one every few days is not a series. Kubernetes
	// only gives the total, so a pod that ran well for months and began to fail
	// today shows up when Kubernetes holds it back.
	restartRecent = 24 * time.Hour
	manyRestarts  = 5
	// This many pods that stop within togetherSpan, in more than one namespace,
	// have one cause between them.
	togetherPods = 4
	togetherSpan = 5 * time.Minute
)

// restartItems names the containers that run out of memory and those that keep
// restarting for another reason, and says once when many stopped together.
func restartItems(in attentionInput) []AttentionItem {
	var oom, again []kubernetes.ContainerRestart
	for _, r := range in.restarts {
		ago := in.now.Sub(r.StoppedAt) // very long when not known
		switch {
		case r.Reason == "OOMKilled" && (r.Waiting || ago <= oomRecent):
			oom = append(oom, r)
		case r.Waiting, r.Restarts >= manyRestarts && ago <= restartRecent && float64(r.Restarts) >= in.now.Sub(r.PodSince).Hours()/24:
			again = append(again, r)
		}
	}
	var items []AttentionItem
	add := func(kind, title string, list []kubernetes.ContainerRestart, why func(kubernetes.ContainerRestart) string) {
		if len(list) == 0 {
			return
		}
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.Waiting != b.Waiting {
				return a.Waiting
			}
			if a.Restarts != b.Restarts {
				return a.Restarts > b.Restarts
			}
			return a.Namespace+"/"+a.Pod+"/"+a.Container < b.Namespace+"/"+b.Pod+"/"+b.Container
		})
		item := AttentionItem{
			ID: kind, Kind: kind, Severity: severityWarning, Basis: basisMeasured, Title: title, Action: "See the pod",
			Path: "/cluster/topology?" + url.Values{"node": {list[0].Node}, "pod": {list[0].Namespace + "/" + list[0].Pod}}.Encode(),
		}
		for _, r := range list[:min(len(list), maxNames)] {
			item.Evidence = append(item.Evidence, restartedName(r)+": "+why(r))
		}
		if more := len(list) - maxNames; more > 0 {
			item.Evidence = append(item.Evidence, fmt.Sprintf("And %d more.", more))
		}
		items = append(items, item)
	}
	verb := "keep"
	if len(again) == 1 {
		verb = "keeps"
	}
	add("restarting", fmt.Sprintf("%s %s restarting", count(len(again), "container"), verb), again, func(r kubernetes.ContainerRestart) string {
		text := count(r.Restarts, "restart") + " in " + spanText(in.now.Sub(r.PodSince))
		if !r.StoppedAt.IsZero() {
			text += ", the last " + spanText(in.now.Sub(r.StoppedAt)) + " ago"
			if r.ExitCode == 0 {
				text += ", without an error"
			} else {
				text += fmt.Sprintf(", with exit code %d", r.ExitCode)
			}
		}
		if r.Waiting {
			text += ". It is down now, waiting for the next try"
		}
		return text + "."
	})
	add("oom-killed", fmt.Sprintf("%s ran out of memory", count(len(oom), "container")), oom, func(r kubernetes.ContainerRestart) string {
		text := "killed"
		if !r.StoppedAt.IsZero() {
			text += " " + spanText(in.now.Sub(r.StoppedAt)) + " ago"
		}
		if r.MemoryLimitGiB > 0 {
			text += ", with a limit of " + memoryText(r.MemoryLimitGiB)
		} else {
			text += ", without a limit: its node was full"
		}
		if r.Waiting {
			text += ". It is down now, waiting for the next try"
		}
		return text + "."
	})
	if item := togetherItem(in); item != nil {
		items = append(items, *item)
	}
	return items
}

// togetherItem is about the containers that stopped within minutes of each
// other in the last day, the largest such group. They run again, so what
// matters is what they have in common.
func togetherItem(in attentionInput) *AttentionItem {
	var stops []kubernetes.ContainerRestart
	for _, r := range in.restarts {
		if !r.Waiting && r.Reason != "OOMKilled" && in.now.Sub(r.StoppedAt) <= restartRecent {
			stops = append(stops, r)
		}
	}
	sort.Slice(stops, func(i, j int) bool {
		a, b := stops[i], stops[j]
		if !a.StoppedAt.Equal(b.StoppedAt) {
			return a.StoppedAt.Before(b.StoppedAt)
		}
		return restartedName(a) < restartedName(b)
	})
	var group []kubernetes.ContainerRestart
	most := 0
	for i := range stops {
		pods, namespaces := map[string]bool{}, map[string]bool{}
		j := i
		for ; j < len(stops) && stops[j].StoppedAt.Sub(stops[i].StoppedAt) <= togetherSpan; j++ {
			pods[stops[j].Namespace+"/"+stops[j].Pod] = true
			namespaces[stops[j].Namespace] = true
		}
		if len(pods) >= togetherPods && len(namespaces) > 1 && len(pods) >= most { // the latest of equals
			group, most = stops[i:j], len(pods)
		}
	}
	if group == nil {
		return nil
	}
	nodes := map[string]bool{}
	var pods []string
	for _, r := range group {
		nodes[r.Node] = true
		pods = append(pods, restartedName(r))
	}
	first, last := group[0], group[len(group)-1]
	where := "On " + count(len(nodes), "node") + "."
	if len(nodes) == 1 {
		where = "All on node " + shortNode(first.Node) + "."
	}
	// Rounded up: "within 1 minute" must not stand for 88 seconds.
	return &AttentionItem{
		ID: "restarted-together", Kind: "restarted-together", Severity: severityWarning, Basis: basisMeasured,
		Since: first.StoppedAt.UTC().Format(time.RFC3339),
		Title: fmt.Sprintf("%s restarted within %s, %s ago", count(len(group), "container"), spanText(last.StoppedAt.Sub(first.StoppedAt)+29*time.Second), spanText(in.now.Sub(last.StoppedAt))),
		Evidence: []string{
			names(pods) + ".", where,
			"They run again. So many at once have one cause: often the Kubernetes API, or the node's network, did not answer for a moment. The end of their previous logs says which.",
		},
		Action: "See the pod",
		Path:   "/cluster/topology?" + url.Values{"node": {first.Node}, "pod": {first.Namespace + "/" + first.Pod}}.Encode(),
	}
}

func restartedName(r kubernetes.ContainerRestart) string {
	name := r.Namespace + "/" + r.Pod
	if !r.Alone {
		name += " (" + r.Container + ")"
	}
	return name
}

// spanText is a length of time in its largest unit.
func spanText(d time.Duration) string {
	switch {
	case d < 90*time.Minute:
		return count(max(int(d.Round(time.Minute).Minutes()), 1), "minute")
	case d < 48*time.Hour:
		return count(int(d.Round(time.Hour).Hours()), "hour")
	}
	return count(int((d+12*time.Hour).Hours()/24), "day")
}

func memoryText(gib float64) string {
	if gib < 1 {
		return fmt.Sprintf("%.0f MiB", gib*1024)
	}
	return fmt.Sprintf("%.3g GiB", gib)
}
