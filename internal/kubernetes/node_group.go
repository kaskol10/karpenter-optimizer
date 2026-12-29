package kubernetes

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
