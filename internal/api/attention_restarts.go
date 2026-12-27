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
	// A container keeps restarting with this many restarts, the last one within
	// restartRecent: an old series that ended is no longer a problem.
	restartRecent = 24 * time.Hour
	manyRestarts  = 5
)

// restartItems names the containers that run out of memory and those that keep
// restarting for another reason.
func restartItems(in attentionInput) []AttentionItem {
	var oom, again []kubernetes.ContainerRestart
	for _, r := range in.restarts {
		ago := in.now.Sub(r.StoppedAt) // very long when not known
		switch {
		case r.Reason == "OOMKilled" && (r.Waiting || ago <= oomRecent):
			oom = append(oom, r)
		case r.Waiting, r.Restarts >= manyRestarts && ago <= restartRecent:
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
	return items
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
