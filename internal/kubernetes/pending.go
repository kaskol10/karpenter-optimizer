package kubernetes

import (
	"context"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// A pod being created is only looked into after a while: most start in
	// seconds. No more than lookIntoMax of them, to keep the list quick.
	lookIntoAfter = 2 * time.Minute
	lookIntoMax   = 10
)

// PendingPod is a pod that has not started, and what it waits for.
type PendingPod struct {
	Namespace    string    `json:"namespace"`
	Name         string    `json:"name"`
	WorkloadName string    `json:"workloadName"`
	NodeName     string    `json:"nodeName,omitempty"` // empty: no node takes it
	Since        time.Time `json:"since"`
	Reason       string    `json:"reason,omitempty"` // Unschedulable, ImagePullBackOff, ContainerCreating...
	// Message is the explanation of the scheduler, of the waiting container, or
	// of the last warning about the pod.
	Message string `json:"message,omitempty"`
	Image   string `json:"image,omitempty"` // of the waiting container
	GPU     bool   `json:"gpu,omitempty"`   // it asks for one
	// HeldVolume is set when a volume for one node at a time is in use on
	// another one.
	HeldVolume *HeldVolume `json:"heldVolume,omitempty"`
}

// HeldVolume is a claim that another pod keeps.
type HeldVolume struct {
	Claim    string `json:"claim"`
	Pod      string `json:"pod"`
	NodeName string `json:"nodeName"`
	Leaving  bool   `json:"leaving,omitempty"` // that pod is being deleted
	// SameWorkload: it is a pod of another version of the same workload, as in a rolling
	// update that can never finish.
	SameWorkload bool `json:"sameWorkload,omitempty"`
}

// ListPendingPods lists the pods that have not started, cluster-wide.
func (c *Client) ListPendingPods(ctx context.Context) ([]PendingPod, error) {
	list, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: "status.phase=Pending"})
	if err != nil {
		return nil, fmt.Errorf("failed to list pending pods: %w", err)
	}
	var out []PendingPod
	looked := 0
	neighbours := map[string][]corev1.Pod{} // by namespace
	for i := range list.Items {
		pod := &list.Items[i]
		if pod.Status.Phase != corev1.PodPending || pod.DeletionTimestamp != nil {
			continue
		}
		info, _ := buildPodInfoFromObject(pod)
		if info == nil {
			continue
		}
		p := PendingPod{Namespace: pod.Namespace, Name: pod.Name, WorkloadName: info.WorkloadName, NodeName: pod.Spec.NodeName, Since: pod.CreationTimestamp.Time, GPU: podGPURequest(pod) > 0}
		for _, cond := range pod.Status.Conditions {
			if cond.Type != corev1.PodScheduled {
				continue
			}
			if cond.Status == corev1.ConditionFalse {
				p.Reason, p.Message = cond.Reason, cond.Message
			}
			if !cond.LastTransitionTime.IsZero() {
				p.Since = cond.LastTransitionTime.Time
			}
		}
		if p.NodeName != "" {
			p.Reason, p.Message, p.Image = waitingFor(pod)
			if p.Reason == containerCreating && time.Since(p.Since) > lookIntoAfter && looked < lookIntoMax {
				looked++
				// Only an explanation: without it the pod is still listed.
				if p.HeldVolume = c.heldVolume(ctx, pod, info.WorkloadName, neighbours); p.HeldVolume == nil {
					p.Message = c.lastWarning(ctx, pod)
				}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

const containerCreating = "ContainerCreating"

// waitingFor is what the first waiting container of a placed pod waits for.
func waitingFor(pod *corev1.Pod) (reason, message, image string) {
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, cs := range statuses {
			if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "PodInitializing" {
				return w.Reason, w.Message, cs.Image
			}
		}
	}
	return containerCreating, "", ""
}

func claimsOf(pod *corev1.Pod) []string {
	var out []string
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			out = append(out, v.PersistentVolumeClaim.ClaimName)
		}
	}
	return out
}

// heldVolume finds what keeps a volume of the pod from being attached to its
// node: a volume for one node at a time, in use on another. It reads the pods
// as they are, because Kubernetes warns about it once and forgets the event
// after an hour or so.
func (c *Client) heldVolume(ctx context.Context, pod *corev1.Pod, workload string, neighbours map[string][]corev1.Pod) *HeldVolume {
	claims := claimsOf(pod)
	if len(claims) == 0 {
		return nil
	}
	if _, ok := neighbours[pod.Namespace]; !ok {
		list, err := c.clientset.CoreV1().Pods(pod.Namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil
		}
		neighbours[pod.Namespace] = list.Items
	}
	for _, name := range claims {
		for i := range neighbours[pod.Namespace] {
			other := &neighbours[pod.Namespace][i]
			if other.Name == pod.Name || other.Spec.NodeName == "" || other.Spec.NodeName == pod.Spec.NodeName ||
				other.Status.Phase == corev1.PodSucceeded || other.Status.Phase == corev1.PodFailed || !slices.Contains(claimsOf(other), name) {
				continue
			}
			claim, err := c.clientset.CoreV1().PersistentVolumeClaims(pod.Namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil || slices.Contains(claim.Spec.AccessModes, corev1.ReadWriteMany) || slices.Contains(claim.Spec.AccessModes, corev1.ReadOnlyMany) {
				break // not known, or made to be shared
			}
			info, _ := buildPodInfoFromObject(other)
			return &HeldVolume{
				Claim: name, Pod: other.Name, NodeName: other.Spec.NodeName, Leaving: other.DeletionTimestamp != nil,
				SameWorkload: info != nil && info.WorkloadName == workload && ownerOf(other) != ownerOf(pod),
			}
		}
	}
	return nil
}

// ownerOf is what runs the pod: for a Deployment the ReplicaSet, which is
// another one for each version.
func ownerOf(pod *corev1.Pod) string {
	if o := metav1.GetControllerOf(pod); o != nil {
		return o.Kind + "/" + o.Name
	}
	return ""
}

// lastWarning is the latest warning about a pod, empty when there is none.
func (c *Client) lastWarning(ctx context.Context, pod *corev1.Pod) string {
	events, err := c.clientset.CoreV1().Events(pod.Namespace).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.name=" + pod.Name + ",type=Warning"})
	if err != nil {
		return ""
	}
	var last time.Time
	message := ""
	for i := range events.Items {
		e := &events.Items[i]
		if e.InvolvedObject.Name != pod.Name || e.Type != corev1.EventTypeWarning {
			continue
		}
		at := e.LastTimestamp.Time
		if at.IsZero() {
			at = e.EventTime.Time
		}
		if message == "" || at.After(last) {
			last, message = at, e.Message
		}
	}
	return message
}
