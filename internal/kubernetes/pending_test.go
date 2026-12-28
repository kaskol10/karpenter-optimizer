package kubernetes

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPendingPodsSayWhy(t *testing.T) {
	pod := func(name, set, node, claim string, phase corev1.PodPhase, age time.Duration) *corev1.Pod {
		yes := true
		p := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "shop", Name: name, CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: set, Controller: &yes}},
			},
			Spec: corev1.PodSpec{NodeName: node}, Status: corev1.PodStatus{Phase: phase},
		}
		if claim != "" {
			p.Spec.Volumes = []corev1.Volume{{VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}}
		}
		return p
	}
	claim := func(name string, mode corev1.PersistentVolumeAccessMode) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{mode}}}
	}
	warning := func(name, about, message string, ago time.Duration) *corev1.Event {
		return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Type: corev1.EventTypeWarning, InvolvedObject: corev1.ObjectReference{Name: about}, Message: message, LastTimestamp: metav1.NewTime(time.Now().Add(-ago))}
	}
	old, hour := pod("cache-5d8f7c9b6d-aaaaa", "cache-5d8f7c9b6d", "n1", "cache", corev1.PodRunning, 9*time.Hour), time.Hour
	objects := []runtime.Object{
		old, claim("cache", corev1.ReadWriteOnce), claim("files", corev1.ReadWriteMany),
		pod("cache-7c6b5d4f8c-bbbbb", "cache-7c6b5d4f8c", "n2", "cache", corev1.PodPending, hour),
		pod("backup-6f7d8c9b5b-ccccc", "backup-6f7d8c9b5b", "n2", "cache", corev1.PodPending, hour),
		pod("young-6f7d8c9b5b-ddddd", "young-6f7d8c9b5b", "n2", "cache", corev1.PodPending, time.Second),
		pod("cache-5d8f7c9b6d-eeeee", "cache-5d8f7c9b6d", "n2", "cache", corev1.PodPending, hour),
		pod("files-1-aaaaa", "files-1", "n1", "files", corev1.PodRunning, hour),
		pod("files-2-bbbbb", "files-2", "n2", "files", corev1.PodPending, hour),
		warning("e1", "files-2-bbbbb", "older", 2*hour), warning("e2", "files-2-bbbbb", `secret "keys" not found`, time.Minute), warning("e3", "another", "not about it", 0),
	}
	pods, err := NewClientWithClientset(fake.NewClientset(objects...)).ListPendingPods(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]PendingPod{}
	for _, p := range pods {
		got[p.Name] = p
	}
	if v := got["cache-7c6b5d4f8c-bbbbb"].HeldVolume; v == nil || *v != (HeldVolume{Claim: "cache", Pod: old.Name, NodeName: "n1", SameWorkload: true}) {
		t.Errorf("an update that waits for its own volume: %+v", v)
	}
	if v := got["backup-6f7d8c9b5b-ccccc"].HeldVolume; v == nil || v.SameWorkload || v.Pod != old.Name {
		t.Errorf("another workload's volume: %+v", v)
	}
	if v := got["cache-5d8f7c9b6d-eeeee"].HeldVolume; v == nil || v.SameWorkload {
		t.Errorf("a replica of the same version is no update: %+v", v)
	}
	if p := got["young-6f7d8c9b5b-ddddd"]; p.HeldVolume != nil || p.Reason != "ContainerCreating" {
		t.Errorf("a pod that just started: %+v", p)
	}
	if p := got["files-2-bbbbb"]; p.HeldVolume != nil || p.Message != `secret "keys" not found` {
		t.Errorf("a shared volume holds nobody, the last warning counts: %+v", p)
	}
}
