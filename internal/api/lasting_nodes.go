package api

import "time"

// newNodeAge is how old a node has to be to say what it costs in a month, or to
// count on its room: one that came for a peak or a few jobs is often gone within
// hours.
const newNodeAge = 24 * time.Hour

// lastingNodes leaves out the nodes that started in the last day, which are
// neither a saving nor room for the pods of others, and says how many could have
// been looked at. When all that could be looked at are that new, as on a new
// cluster, none is left out. A node whose start is not known stays.
func lastingNodes(nodes []TopologyNode, now time.Time) (lasting []TopologyNode, left int) {
	looked := 0
	for i := range nodes {
		n := &nodes[i]
		could := spareable(n)
		if could {
			looked++
		}
		if created, err := time.Parse(time.RFC3339, n.CreationTime); err == nil && now.Sub(created) < newNodeAge {
			if could {
				left++
			}
			continue
		}
		lasting = append(lasting, *n)
	}
	if left == looked {
		return nodes, 0
	}
	return lasting, left
}
