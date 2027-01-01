package kubernetes

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Why Karpenter leaves a node as it is (NodeHold.Kind).
const (
	HoldBudget     = "budget"      // a PodDisruptionBudget allows no eviction
	HoldAnnotation = "annotation"  // karpenter.sh/do-not-disrupt
	HoldBlocked    = "blocked"     // any other DisruptionBlocked
	HoldRestless   = "restless"    // pods start on it all the time (RestlessHolds)
	HoldPolicy     = "policy"      // the NodePool turns consolidation off
	HoldSpotOff    = "spot-off"    // swapping Spot for cheaper Spot is off
	HoldSpotChoice = "spot-choice" // too few cheaper Spot types to choose from
	HoldFits       = "fits"        // its pods need it and nothing is cheaper
	HoldOther      = "other"
)

// holdMaxAge drops events of clusters that keep them for days. Karpenter
// repeats a reason about every 15 minutes while it lasts.
const holdMaxAge = 2 * time.Hour

// NodeHold is one reason why Karpenter does not remove or replace a node.
type NodeHold struct {
	Kind string `json:"kind"`
	// Object is the PodDisruptionBudget, pod or CronJob that holds the node
	// (namespace/name), empty for reasons about the node itself.
	Object string `json:"object,omitempty"`
	// Covers is how many pods the budget is for. A budget for one pod that
	// must stay up can never allow an eviction.
	Covers *int `json:"covers,omitempty"`
	// Maker is the object whose operator makes the budget, and puts it back
	// when somebody changes it. nil when there is none.
	Maker    *BudgetMaker `json:"maker,omitempty"`
	Message  string       `json:"message"` // as Karpenter wrote it, when it is from an event
	LastSeen string       `json:"lastSeen"`
}

// BudgetMaker is an object in the namespace of its budget, such as the Cluster
// of CloudNativePG.
type BudgetMaker struct {
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// CloudNativePG says that it is the Cluster of that operator. Its primary always
// has a budget that allows no eviction, also when it has replicas.
func (m *BudgetMaker) CloudNativePG() bool {
	return m != nil && m.Group == "postgresql.cnpg.io" && m.Kind == "Cluster"
}

func budgetMaker(p *policyv1.PodDisruptionBudget) *BudgetMaker {
	o := metav1.GetControllerOf(p)
	if o == nil {
		return nil
	}
	group, _, _ := strings.Cut(o.APIVersion, "/")
	return &BudgetMaker{Group: group, Kind: o.Kind, Name: o.Name}
}

var (
	holdBudgetRe = regexp.MustCompile(`PodDisruptionBudget=\[([^\]]*)\]`)
	holdPodRe    = regexp.MustCompile(`\(Pod=([^)\s]+)\)`)
)

// parseHold reads a DisruptionBlocked or Unconsolidatable message of
// Karpenter. objects has one entry per budget named, or a single one that may
// be empty. An empty kind is a state that passes on its own.
func parseHold(reason, message string) (kind string, objects []string) {
	none := []string{""}
	lower := strings.ToLower(message)
	if reason == "DisruptionBlocked" {
		if m := holdBudgetRe.FindStringSubmatch(message); m != nil {
			if names := strings.FieldsFunc(m[1], func(r rune) bool { return r == ' ' || r == ',' }); len(names) > 0 {
				return HoldBudget, names
			}
		}
		switch {
		case strings.Contains(lower, "pdb"):
			return HoldBudget, none
		case strings.Contains(lower, "do-not-disrupt"):
			if m := holdPodRe.FindStringSubmatch(message); m != nil {
				return HoldAnnotation, []string{m[1]}
			}
			return HoldAnnotation, none
		case strings.Contains(lower, "marked for deletion"), strings.Contains(lower, "nominated"),
			strings.Contains(lower, "initialized"), strings.Contains(lower, "deleting"):
			return "", nil
		}
		return HoldBlocked, none
	}
	switch {
	case strings.Contains(lower, "spottospotconsolidation is disabled"):
		return HoldSpotOff, none
	case strings.Contains(lower, "spottospotconsolidation requires"):
		return HoldSpotChoice, none
	case strings.Contains(lower, "consolidation disabled"):
		return HoldPolicy, none
	case strings.Contains(lower, "can't replace with a cheaper node"), strings.Contains(lower, "can't remove without creating"):
		return HoldFits, none
	}
	return HoldOther, none
}

// NodeHolds returns, per node, why Karpenter does not remove or replace it.
// Budgets and pods that ask to stay are read from the cluster, all of them. The
// other reasons are only in the events Karpenter writes about the node, which
// Kubernetes forgets after about an hour. complete is false when the pods or
// budgets could not be read: then those are from the events too, which name one
// at a time.
func (c *Client) NodeHolds(ctx context.Context) (holds map[string][]NodeHold, complete bool, err error) {
	var (
		wg                sync.WaitGroup
		events            *corev1.EventList
		pdbs              *policyv1.PodDisruptionBudgetList
		pods              *corev1.PodList
		budgetErr, podErr error
	)
	wg.Go(func() {
		events, err = c.clientset.CoreV1().Events("").List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.kind=Node"})
	})
	wg.Go(func() {
		pdbs, budgetErr = c.clientset.PolicyV1().PodDisruptionBudgets("").List(ctx, metav1.ListOptions{})
	})
	wg.Go(func() { pods, podErr = c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{}) })
	wg.Wait()
	if err != nil {
		return nil, false, err
	}
	out := map[string][]NodeHold{}
	if complete = budgetErr == nil && podErr == nil; complete {
		out = podHolds(pods.Items, pdbs.Items, time.Now())
	}

	type key struct{ node, kind, object string }
	latest := map[key]NodeHold{}
	seen := map[key]time.Time{}
	for _, e := range events.Items {
		if !isHoldEvent(e) {
			continue
		}
		_, last := eventTimes(e)
		if time.Since(last) > holdMaxAge {
			continue
		}
		kind, objects := parseHold(e.Reason, e.Message)
		if kind == "" || (complete && (kind == HoldBudget || kind == HoldAnnotation)) {
			continue
		}
		for _, object := range objects {
			h := NodeHold{Kind: kind, Object: object, Message: e.Message, LastSeen: last.UTC().Format(time.RFC3339)}
			k := key{e.InvolvedObject.Name, kind, object}
			if at, ok := seen[k]; ok && !last.After(at) {
				continue
			}
			latest[k], seen[k] = h, last
		}
	}
	for k, h := range latest {
		out[k.node] = append(out[k.node], h)
	}
	for _, holds := range out {
		sort.Slice(holds, func(i, j int) bool {
			if holds[i].Kind != holds[j].Kind {
				return holds[i].Kind < holds[j].Kind
			}
			return holds[i].Object < holds[j].Object
		})
	}
	return out, complete, nil
}

func isHoldEvent(e corev1.Event) bool {
	return e.InvolvedObject.Kind == "Node" && e.InvolvedObject.Name != "" &&
		(e.Reason == "DisruptionBlocked" || e.Reason == "Unconsolidatable") &&
		strings.Contains(e.Source.Component+" "+e.ReportingController, "karpenter")
}
