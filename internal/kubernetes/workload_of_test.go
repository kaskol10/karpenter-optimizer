package kubernetes

import "testing"

func TestWorkloadOf(t *testing.T) {
	for _, c := range [][5]string{
		{"web-7d9c5-x2x4z", "ReplicaSet", "web-7d9c5", "web", "deployment"},
		{"db-0", "StatefulSet", "db", "db", "statefulset"},
		{"agent-x2x4z", "DaemonSet", "agent", "agent", "daemonset"},
		{"report-29000000-x2x4z", "Job", "report-29000000", "report", "job"},
		{"main-db-1", "Cluster", "main-db", "main-db", ""},
		{"ci-abc-runner-x2x4z", "EphemeralRunner", "ci-abc-runner-x2x4z", "ci-abc-runner", ""},
		{"kube-proxy-node-a", "Node", "node-a", "kube-proxy-node-a", ""},
		{"alone", "", "", "alone", ""},
	} {
		if name, kind := WorkloadOf(c[0], c[1], c[2]); name != c[3] || kind != c[4] {
			t.Errorf("%v = %q, %q", c, name, kind)
		}
	}
}

func TestNodeFromLabels(t *testing.T) {
	n := NodeFromLabels("a", map[string]string{"node.kubernetes.io/instance-type": "g5.xlarge", "eks.amazonaws.com/nodegroup": "gpu", "eks.amazonaws.com/capacityType": "SPOT", "nvidia.com/gpu.count": "2", "nvidia.com/gpu.memory": "1000"})
	if n.InstanceType != "g5.xlarge" || n.NodeGroup != "gpu" || n.NodePool != "" || n.CapacityType != "spot" || n.GPUCapacity != 2 || n.GPUMemTotalMiB != 2000 {
		t.Errorf("node = %+v", n)
	}
}
