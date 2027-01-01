package kubernetes

import "strconv"

// nodeGroupLabels is where managed Kubernetes services write the group or pool
// a node belongs to.
var nodeGroupLabels = []string{
	"eks.amazonaws.com/nodegroup",
	"cloud.google.com/gke-nodepool",
	"kubernetes.azure.com/agentpool",
	"k8s.scaleway.com/pool-name",
}

// nodeGroup is the provider's group of a node that Karpenter does not manage;
// empty for Karpenter nodes and when the provider names none.
func nodeGroup(labels map[string]string) string {
	if labels["karpenter.sh/nodepool"] != "" {
		return ""
	}
	for _, l := range nodeGroupLabels {
		if g := labels[l]; g != "" {
			return g
		}
	}
	return ""
}

const (
	gpuCountLabel  = "nvidia.com/gpu.count"
	gpuMemoryLabel = "nvidia.com/gpu.memory"
)

// NodeLabels is the labels that NodeFromLabels reads.
var NodeLabels = append([]string{
	"node.kubernetes.io/instance-type", "karpenter.sh/nodepool", "karpenter.sh/capacity-type", "eks.amazonaws.com/capacityType", gpuCountLabel, gpuMemoryLabel,
}, nodeGroupLabels...)

// NodeFromLabels is what the labels of a node say about it, for one that is not
// there any more.
func NodeFromLabels(name string, labels map[string]string) NodeInfo {
	n := NodeInfo{
		Name: name, NodePool: labels["karpenter.sh/nodepool"], NodeGroup: nodeGroup(labels),
		InstanceType: labels["node.kubernetes.io/instance-type"], CapacityType: placementCapacityType(labels),
	}
	n.GPUCapacity, _ = strconv.ParseFloat(labels[gpuCountLabel], 64)
	memory, _ := strconv.ParseFloat(labels[gpuMemoryLabel], 64)
	n.GPUMemTotalMiB = memory * n.GPUCapacity
	return n
}
