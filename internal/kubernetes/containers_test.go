package kubernetes

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestListPodContainers(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	ask := func(cpu, memory string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "db-0", OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: "db"}}},
		Spec: corev1.PodSpec{
			NodeName:       "node-1",
			InitContainers: []corev1.Container{{Name: "setup"}, {Name: "proxy", RestartPolicy: &always}},
			Containers:     []corev1.Container{{Name: "db", Resources: corev1.ResourceRequirements{Requests: ask("250m", "512Mi"), Limits: ask("1", "1Gi")}}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "db", LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"}},
		}}},
	}
	done := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "done"}, Spec: corev1.PodSpec{NodeName: "node-1"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}
	got, err := NewClientWithClientset(fake.NewClientset(pod, done)).ListPodContainers(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	p := got[0]
	if p.WorkloadName != "db" || p.WorkloadType != "statefulset" || len(p.Containers) != 2 || p.Containers[1].Name != "proxy" {
		t.Errorf("pod = %+v", p)
	}
	if want := (Container{Name: "db", CPURequest: 0.25, MemoryRequestGiB: 0.5, CPULimit: 1, MemoryLimitGiB: 1, OOMKilled: true}); p.Containers[0] != want {
		t.Errorf("container = %+v, want %+v", p.Containers[0], want)
	}
}
