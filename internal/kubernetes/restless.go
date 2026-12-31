package kubernetes

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	// restlessWindow is how far back pod starts are looked at, about as long as
	// Kubernetes keeps events, and restlessMin how much of it must be known.
	restlessWindow = time.Hour
	restlessMin    = 30 * time.Minute
	restlessNames  = 5
)

// PodStart is a pod that the scheduler put on a node.
type PodStart struct {
	At time.Time
	// Workload is namespace/name of what made the pod, as far as its name
	// says: the event has nothing else, and the pod may be gone.
	Workload string
}

// The name of a pod of a CronJob: the job's name, the minute it was due and a suffix.
var cronPodRe = regexp.MustCompile(`^(.+)-\d{8}-[a-z0-9]{5}$`)

// The hash of a ReplicaSet, between the name of the Deployment and the suffix.
var replicaSetHash = regexp.MustCompile(`-[bcdfghjklmnpqrstvwxz2456789]{8,10}$`)

// PodStarts returns the pods that were put on each node in the last hour, from
// the events of the scheduler.
func (c *Client) PodStarts(ctx context.Context) (map[string][]PodStart, error) {
	events, err := c.clientset.CoreV1().Events("").List(ctx, metav1.ListOptions{FieldSelector: "reason=Scheduled"})
	if err != nil {
		return nil, err
	}
	out := map[string][]PodStart{}
	for _, e := range events.Items {
		if node, start, ok := podStart(e); ok && time.Since(start.At) <= restlessWindow {
			out[node] = append(out[node], start)
		}
	}
	return out, nil
}

func podStart(e corev1.Event) (node string, start PodStart, ok bool) {
	at := strings.LastIndex(e.Message, " to ")
	if e.Reason != "Scheduled" || e.InvolvedObject.Kind != "Pod" || at < 0 {
		return "", PodStart{}, false
	}
	name := e.InvolvedObject.Name
	if m := cronPodRe.FindStringSubmatch(name); m != nil {
		name = m[1]
	} else if made := WithoutPodSuffix(name); made != name {
		name = replicaSetHash.ReplaceAllString(made, "")
	}
	_, last := eventTimes(e)
	return strings.TrimSpace(e.Message[at+len(" to "):]), PodStart{At: last, Workload: e.InvolvedObject.Namespace + "/" + name}, true
}

// ConsolidateAfter returns, by NodePool, how long a node must go without a pod
// that starts or ends before Karpenter looks at it. NodePools without such a
// time, or with "Never", are left out.
func (c *Client) ConsolidateAfter(ctx context.Context) (map[string]time.Duration, error) {
	if c.dynamicClient == nil {
		return nil, nil
	}
	gvr, err := c.discoverNodePoolResource(ctx)
	if err != nil {
		return nil, err
	}
	pools, err := c.dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]time.Duration{}
	for _, p := range pools.Items {
		text, _, _ := unstructured.NestedString(p.Object, "spec", "disruption", "consolidateAfter")
		if d, err := time.ParseDuration(text); err == nil && d > 0 {
			out[p.GetName()] = d
		}
	}
	return out, nil
}

// RestlessHolds says that pods start on a node so often that Karpenter never
// gets to look at it: no event says so. There is one hold for each workload
// that starts the most, all with the same message. Pods that end count for
// Karpenter too, so this rather says too little than too much.
func RestlessHolds(starts []PodStart, wait time.Duration, now time.Time) []NodeHold {
	if wait <= 0 || len(starts) == 0 {
		return nil
	}
	starts = append([]PodStart{}, starts...)
	sort.Slice(starts, func(i, j int) bool { return starts[i].At.Before(starts[j].At) })
	if now.Sub(starts[0].At) < restlessMin {
		return nil
	}
	longest, by := time.Duration(0), map[string]int{}
	for i, s := range starts {
		next := now
		if i+1 < len(starts) {
			next = starts[i+1].At
		}
		longest = max(longest, next.Sub(s.At))
		by[s.Workload]++
	}
	if longest >= wait {
		return nil
	}
	names := make([]string, 0, len(by))
	for name := range by {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if by[names[i]] != by[names[j]] {
			return by[names[i]] > by[names[j]]
		}
		return names[i] < names[j]
	})
	message := fmt.Sprintf("%d pods started on it in the last %d minutes, never more than %s apart. Karpenter waits for %s without a change (consolidateAfter).",
		len(starts), int(now.Sub(starts[0].At).Minutes()), shortDuration(longest), shortDuration(wait))
	var out []NodeHold
	for _, name := range names[:min(len(names), restlessNames)] {
		out = append(out, NodeHold{Kind: HoldRestless, Object: name, Message: message, LastSeen: starts[len(starts)-1].At.UTC().Format(time.RFC3339)})
	}
	return out
}

// shortDuration is 5m for 5m0s.
func shortDuration(d time.Duration) string {
	s := d.Round(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
