package kubernetes

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// disruptingNode is how Karpenter says why it removes a node, such as
// "Disrupting Node: Empty". Older versions add the decision, "Empty/Delete".
var disruptingNode = regexp.MustCompile(`^Disrupting Node(?:Claim)?: ([A-Za-z]+)`)

// GetRecentNodeDeletions returns the nodes that left in the last hours, the
// latest first, as far as there still are events of them: Kubernetes often
// keeps those for an hour only.
func (c *Client) GetRecentNodeDeletions(ctx context.Context, sinceHours int) ([]NodeDisruptionInfo, error) {
	events, err := c.clientset.CoreV1().Events("").List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.kind=Node"})
	if err != nil {
		return nil, err
	}
	// After the events, so that a node which joined since is not taken for gone.
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	there := make(map[string]bool, len(nodes.Items))
	for _, n := range nodes.Items {
		there[n.Name] = true
	}
	return goneNodes(events.Items, there, time.Now().Add(-time.Duration(sinceHours)*time.Hour)), nil
}

func goneNodes(events []corev1.Event, there map[string]bool, since time.Time) []NodeDisruptionInfo {
	byNode := map[string]*NodeDisruptionInfo{}
	for _, e := range events {
		name, last := e.InvolvedObject.Name, e.LastTimestamp.Time
		if name == "" || there[name] || last.Before(since) || !isLeaving(e) {
			continue
		}
		d := byNode[name]
		if d == nil {
			d = &NodeDisruptionInfo{NodeName: name, FirstSeen: last.Format(time.RFC3339), LastSeen: last.Format(time.RFC3339)}
			byNode[name] = d
		}
		d.EventCount++
		if last.Before(parseTime(d.FirstSeen)) {
			d.FirstSeen = last.Format(time.RFC3339)
		}
		if last.After(parseTime(d.LastSeen)) {
			d.LastSeen = last.Format(time.RFC3339)
		}
		// An interruption is the cause of what Karpenter does next.
		if strings.Contains(e.Reason, "Interrupt") {
			d.Reason, d.Message = e.Reason, e.Message
		} else if m := disruptingNode.FindStringSubmatch(e.Message); m != nil && d.Reason == "" {
			d.Reason, d.Message = m[1], e.Message
		}
	}
	out := make([]NodeDisruptionInfo, 0, len(byNode))
	for _, d := range byNode {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeen != out[j].LastSeen {
			return out[i].LastSeen > out[j].LastSeen
		}
		return out[i].NodeName < out[j].NodeName
	})
	return out
}

// isLeaving tells the end of a node from the other things said about it. The
// node controller says RemovingNode, also where there is no Karpenter.
func isLeaving(e corev1.Event) bool {
	return strings.Contains(e.Reason, "Terminating") || strings.Contains(e.Reason, "Interrupt") ||
		e.Reason == "RemovingNode" || disruptingNode.MatchString(e.Message)
}
