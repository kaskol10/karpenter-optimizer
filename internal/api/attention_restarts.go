package api

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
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
	// A series has ended when the container has now run this many times longer
	// than it did between two restarts, and for at least an hour.
	quietTimes = 3
	quietLeast = time.Hour
	// notReadyLeast is how long a pod may take to become ready.
	notReadyLeast = 15 * time.Minute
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
		case r.Waiting, r.Restarts >= manyRestarts && ago <= restartRecent && float64(r.Restarts) >= in.now.Sub(r.PodSince).Hours()/24 && !quiet(r, ago):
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
			switch {
			case r.ExitCode != 0:
				text += fmt.Sprintf(", with exit code %d", r.ExitCode)
			case r.Probe == nil:
				text += ", without an error"
			}
		}
		if r.Waiting {
			text += ". It is down now, waiting for the next try"
		}
		if r.Probe != nil {
			text += ". " + probeText(r.Probe) + ", and Kubernetes restarts it for that"
			if r.Probe.Slow {
				text += ". If the app is only slow, give the probe more time (timeoutSeconds) or the app more CPU"
			}
		}
		return text + "."
	})
	if item := oomItem(in.now, oom); item != nil {
		items = append(items, *item)
	}
	if item := notReadyItem(in, again); item != nil {
		items = append(items, *item)
	}
	if item := togetherItem(in); item != nil {
		items = append(items, *item)
	}
	return items
}

// oomItem names the workloads with containers that ran out of memory: the pods
// of one have the same limit, so they are one line and one change.
func oomItem(now time.Time, killed []kubernetes.ContainerRestart) *AttentionItem {
	if len(killed) == 0 {
		return nil
	}
	type key struct {
		namespace, workload, container string
		limit                          float64
	}
	groups := map[key][]kubernetes.ContainerRestart{}
	var order []key
	limited := false
	for _, r := range killed {
		k := key{r.Namespace, orText(r.Workload, r.Pod), r.Container, r.MemoryLimitGiB}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
		limited = limited || r.MemoryLimitGiB > 0
	}
	down := func(k key) bool {
		return slices.ContainsFunc(groups[k], func(r kubernetes.ContainerRestart) bool { return r.Waiting })
	}
	latest := func(k key) kubernetes.ContainerRestart {
		return slices.MaxFunc(groups[k], func(a, b kubernetes.ContainerRestart) int { return a.StoppedAt.Compare(b.StoppedAt) })
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if down(a) != down(b) {
			return down(a)
		}
		if len(groups[a]) != len(groups[b]) {
			return len(groups[a]) > len(groups[b])
		}
		if x, y := latest(a).StoppedAt, latest(b).StoppedAt; !x.Equal(y) {
			return x.After(y)
		}
		return a.namespace+"/"+a.workload+"/"+a.container < b.namespace+"/"+b.workload+"/"+b.container
	})
	first := latest(order[0])
	item := &AttentionItem{
		ID: "oom-killed", Kind: "oom-killed", Severity: severityWarning, Basis: basisMeasured, Action: "See the pod",
		Title: fmt.Sprintf("%s ran out of memory", count(len(killed), "container")),
		Path:  "/cluster/topology?" + url.Values{"node": {first.Node}, "pod": {first.Namespace + "/" + first.Pod}}.Encode(),
	}
	for _, k := range order[:min(len(order), maxNames)] {
		list, last := groups[k], latest(k)
		text := restartedName(last) + ": killed"
		if len(list) > 1 {
			text = k.namespace + "/" + k.workload
			if !last.Alone {
				text += " (" + k.container + ")"
			}
			text += ": killed in " + count(len(list), "pod")
		}
		if !last.StoppedAt.IsZero() {
			if len(list) > 1 {
				text += ", the last"
			}
			text += " " + spanText(now.Sub(last.StoppedAt)) + " ago"
		}
		if k.limit > 0 {
			text += ", with a limit of " + memoryText(k.limit)
		} else {
			text += ", without a limit: the node was full"
		}
		if down(k) {
			text += ". It is down now, waiting for the next try"
		}
		item.Evidence = append(item.Evidence, text+".")
	}
	if more := len(order) - maxNames; more > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("And %d more.", more))
	}
	if limited {
		item.Evidence = append(item.Evidence, "Use cannot go above the limit, so what they need is not known. Raise the limit in steps until the use settles; if it keeps growing, it is a leak.")
	}
	return item
}

// quiet is true when a series of restarts has ended: a container that failed a
// few times while its database started, and has run well since.
func quiet(r kubernetes.ContainerRestart, ago time.Duration) bool {
	between := r.StoppedAt.Sub(r.PodSince) / time.Duration(r.Restarts)
	return ago > max(quietTimes*between, quietLeast)
}

// probeText says how often a probe failed and why.
func probeText(p *kubernetes.ProbeFailure) string {
	text := "Its " + strings.ToLower(p.Kind) + " probe failed"
	switch { // a kubelet writes only a few events per pod: there can be more
	case p.Times > 1:
		text += fmt.Sprintf(" at least %d times", p.Times)
	case p.Times == 1:
		text += " 1 time"
	}
	if p.Times > 1 {
		text += " in " + spanText(p.Last.Sub(p.First))
	}
	switch {
	case p.Slow && p.TimeoutSeconds > 0:
		text += ": no answer within " + count(p.TimeoutSeconds, "second")
	case p.Slow:
		text += ": no answer in time"
	case p.Cause != "":
		text += ": " + p.Cause
	}
	return text
}

// notReadyItem names the pods that run and cost, but get no traffic. A pod that
// keeps restarting is already listed for that.
func notReadyItem(in attentionInput, again []kubernetes.ContainerRestart) *AttentionItem {
	listed := map[string]bool{}
	for _, r := range again {
		listed[r.Namespace+"/"+r.Pod] = true
	}
	var pods []kubernetes.NotReadyPod
	for _, p := range in.notReady {
		if in.now.Sub(p.Since) >= notReadyLeast && !listed[p.Namespace+"/"+p.Pod] {
			pods = append(pods, p)
		}
	}
	if len(pods) == 0 {
		return nil
	}
	sort.Slice(pods, func(i, j int) bool {
		a, b := pods[i], pods[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.Before(b.Since)
		}
		return a.Namespace+"/"+a.Pod < b.Namespace+"/"+b.Pod
	})
	title := "1 pod runs but is not ready"
	if len(pods) > 1 {
		title = fmt.Sprintf("%d pods run but are not ready", len(pods))
	}
	item := &AttentionItem{
		ID: "not-ready", Kind: "not-ready", Severity: severityWarning, Basis: basisMeasured, Title: title, Action: "See the pod",
		Since: pods[0].Since.UTC().Format(time.RFC3339),
		Path:  "/cluster/topology?" + url.Values{"node": {pods[0].Node}, "pod": {pods[0].Namespace + "/" + pods[0].Pod}}.Encode(),
	}
	for _, p := range pods[:min(len(pods), maxNames)] {
		name := p.Namespace + "/" + p.Pod
		if !p.Alone {
			name += " (" + p.Container + ")"
		}
		text := name + ": not ready for " + spanText(in.now.Sub(p.Since)) + ", so its Services send it nothing."
		if p.Probe != nil {
			text += " " + probeText(p.Probe) + "."
		}
		item.Evidence = append(item.Evidence, text)
	}
	if more := len(pods) - maxNames; more > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("And %d more.", more))
	}
	return item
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
