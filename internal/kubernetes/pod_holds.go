package kubernetes

import (
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const (
	doNotDisrupt   = "karpenter.sh/do-not-disrupt"
	disruptedTaint = "karpenter.sh/disrupted"
)

// podHolds is everything on each node that stops Karpenter from moving its
// pods now, by the rules of Karpenter (ValidatePodsDisruptable). Its events
// stop at the first one it finds, so the next only shows when that is gone.
func podHolds(pods []corev1.Pod, pdbs []policyv1.PodDisruptionBudget, now time.Time) map[string][]NodeHold {
	type budget struct {
		*policyv1.PodDisruptionBudget
		selector labels.Selector
	}
	budgets := map[string][]budget{}
	for i := range pdbs {
		p := &pdbs[i]
		// A budget without a valid selector is for no pod.
		if selector, err := metav1.LabelSelectorAsSelector(p.Spec.Selector); err == nil {
			budgets[p.Namespace] = append(budgets[p.Namespace], budget{p, selector})
		}
	}
	seen := now.UTC().Format(time.RFC3339)
	out := map[string][]NodeHold{}
	named := map[[2]string]bool{}
	for i := range pods {
		pod := &pods[i]
		node := pod.Spec.NodeName
		if node == "" || pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		name := pod.Namespace + "/" + pod.Name
		if asksToStay(pod, now) {
			out[node] = append(out[node], NodeHold{Kind: HoldAnnotation, Object: name, Message: "Pod " + name + " has the annotation " + doNotDisrupt, LastSeen: seen})
			continue
		}
		if staysOnDrain(pod) {
			continue
		}
		var of []budget
		for _, b := range budgets[pod.Namespace] {
			if b.selector.Matches(labels.Set(pod.Labels)) {
				of = append(of, b)
			}
		}
		if len(of) > 1 {
			names := make([]string, len(of))
			for j, b := range of {
				names[j] = b.Name
			}
			out[node] = append(out[node], NodeHold{Kind: HoldBlocked, LastSeen: seen,
				Message: fmt.Sprintf("Pod %s has %d disruption budgets (%s). Kubernetes does not evict a pod with more than one.", name, len(of), strings.Join(names, ", "))})
			continue
		}
		if len(of) == 0 || of[0].Status.DisruptionsAllowed > 0 || mayGoUnready(of[0].PodDisruptionBudget, pod) {
			continue
		}
		object := of[0].Namespace + "/" + of[0].Name
		if k := [2]string{node, object}; !named[k] {
			named[k] = true
			covers := int(of[0].Status.ExpectedPods)
			out[node] = append(out[node], NodeHold{Kind: HoldBudget, Object: object, Covers: &covers, Maker: budgetMaker(of[0].PodDisruptionBudget),
				Message: "PodDisruptionBudget " + object + " allows no eviction now", LastSeen: seen})
		}
	}
	return out
}

// asksToStay reads the annotation: "true", or for how long from the start of
// the pod.
func asksToStay(pod *corev1.Pod, now time.Time) bool {
	value := pod.Annotations[doNotDisrupt]
	if value == "true" {
		return true
	}
	wait, err := time.ParseDuration(value)
	return err == nil && (pod.Status.StartTime == nil || now.Before(pod.Status.StartTime.Add(wait)))
}

// staysOnDrain says that Karpenter does not evict the pod: the kubelet runs it
// from a file, or it tolerates the taint of a node that is being removed.
func staysOnDrain(pod *corev1.Pod) bool {
	for _, o := range pod.OwnerReferences {
		if o.APIVersion == "v1" && o.Kind == "Node" {
			return true
		}
	}
	for _, t := range pod.Spec.Tolerations {
		effect := t.Effect == "" || t.Effect == corev1.TaintEffectNoSchedule
		key := t.Key == disruptedTaint || (t.Key == "" && t.Operator == corev1.TolerationOpExists)
		if effect && key && (t.Operator == corev1.TolerationOpExists || t.Value == "") {
			return true
		}
	}
	return false
}

// mayGoUnready: with AlwaysAllow a budget does not keep a pod that is not ready.
func mayGoUnready(p *policyv1.PodDisruptionBudget, pod *corev1.Pod) bool {
	if p.Spec.UnhealthyPodEvictionPolicy == nil || *p.Spec.UnhealthyPodEvictionPolicy != policyv1.AlwaysAllow {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionFalse
		}
	}
	return false
}
