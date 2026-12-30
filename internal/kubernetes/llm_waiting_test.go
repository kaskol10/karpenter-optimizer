package kubernetes

import (
	"context"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestWaitingLLMPods(t *testing.T) {
	pod := func(name, image, node string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "llm", Name: name},
			Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "main", Image: image}}},
			Status:     corev1.PodStatus{Phase: phase},
		}
	}
	c := &Client{clientset: fake.NewClientset(
		pod("small", "vllm/vllm-openai:v1", "", corev1.PodPending),
		pod("big", "vllm/vllm-openai:v1", "gpu-1", corev1.PodPending),
		pod("runs", "vllm/vllm-openai:v1", "gpu-1", corev1.PodRunning),
		pod("web", "nginx:1", "", corev1.PodPending),
	)}
	got, err := c.WaitingLLMPods(context.Background())
	want := []WaitingLLMPod{{Namespace: "llm", Name: "big"}, {Namespace: "llm", Name: "small", NoNode: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("waiting = %+v, %v", got, err)
	}
}
