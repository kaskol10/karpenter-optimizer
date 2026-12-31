package kubernetes

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestWorkloadOfPod(t *testing.T) {
	yes := true
	for _, tc := range []struct {
		pod, kind, owner string
		controller       *bool
		wantName, want   string
	}{
		{"web-7d9f-abcde", "ReplicaSet", "web-7d9f", &yes, "web", "deployment"},
		{"db-0", "StatefulSet", "db", &yes, "db", "statefulset"},
		{"agent-x2x4z", "DaemonSet", "agent", &yes, "agent", "daemonset"},
		{"report-29412345-abcde", "Job", "report-29412345", &yes, "report", "job"},
		{"migrate-v2-abcde", "Job", "migrate-v2", &yes, "migrate-v2", "job"},
		{"orders-db-2", "Cluster", "orders-db", &yes, "orders-db", "pod"},
		{"ci-runner-x2x4z", "Runner", "ci-runner-x2x4z", &yes, "ci-runner", "pod"},
		{"ci-first", "Runner", "ci-first", &yes, "ci-first", "pod"},
		{"kube-proxy-node-1", "Node", "node-1", &yes, "kube-proxy-node-1", "pod"},
		{"helper", "ConfigMap", "settings", nil, "helper", "pod"},
	} {
		info, _ := buildPodInfoFromObject(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: tc.pod, Namespace: "shop",
			OwnerReferences: []metav1.OwnerReference{{Kind: tc.kind, Name: tc.owner, Controller: tc.controller}},
		}})
		if info.WorkloadName != tc.wantName || info.WorkloadType != tc.want {
			t.Errorf("%s of %s %s = %s %s, want %s %s", tc.pod, tc.kind, tc.owner, info.WorkloadType, info.WorkloadName, tc.want, tc.wantName)
		}
	}
}
