package api

import (
	"context"
	"sort"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

const nodeHoldsTimeout = 30 * time.Second

// HeldNode is a Karpenter node with what keeps it as it is.
type HeldNode struct {
	Name         string `json:"name"`
	NodePool     string `json:"nodePool"`
	InstanceType string `json:"instanceType,omitempty"`
	CapacityType string `json:"capacityType,omitempty"`
	// Why is the reason that weighs most (kubernetes.Hold*), empty when
	// Karpenter gave none lately.
	Why   string                `json:"why,omitempty"`
	Holds []kubernetes.NodeHold `json:"holds"`
	// At today's prices. nil when the node, or its pods, could not be priced.
	CostPerMonth *float64 `json:"costPerMonth,omitempty"`
	FreePerMonth *float64 `json:"freePerMonth,omitempty"`
}

// NodeHoldsReport is GET /disruptions/holds.
type NodeHoldsReport struct {
	Nodes []HeldNode `json:"nodes"`
	// Complete says that every budget and pod that holds a node is listed.
	Complete  bool   `json:"complete"`
	Currency  string `json:"currency"`
	CheckedAt string `json:"checkedAt"`
}

// holdWeight puts first what stops Karpenter from touching the node at all.
var holdWeight = map[string]int{
	kubernetes.HoldBudget: 1, kubernetes.HoldAnnotation: 2, kubernetes.HoldBlocked: 3, kubernetes.HoldRestless: 4, kubernetes.HoldPolicy: 5,
	kubernetes.HoldSpotOff: 6, kubernetes.HoldSpotChoice: 7, kubernetes.HoldOther: 8, kubernetes.HoldFits: 9,
}

// getNodeHolds godoc
// @Summary      What keeps Karpenter from removing or replacing nodes
// @Description  Every Karpenter node with every disruption budget and do-not-disrupt pod that keeps it, the reasons Karpenter gave in its events of the last hour or so (Spot consolidation off, nothing cheaper), or because pods start on it more often than consolidateAfter of its NodePool, its cost a month and the part of it that no pod requests.
// @Tags         nodes
// @Produce      json
// @Success      200  {object}  NodeHoldsReport
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /disruptions/holds [get]
func (s *Server) getNodeHolds(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), nodeHoldsTimeout)
	defer cancel()
	nodes, complete, err := s.nodeHolds(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, NodeHoldsReport{Nodes: nodes, Complete: complete, Currency: recommender.Currency(s.config), CheckedAt: time.Now().UTC().Format(time.RFC3339)})
}

func (s *Server) nodeHolds(ctx context.Context) (nodes []HeldNode, complete bool, err error) {
	holds, complete, err := s.k8sClient.NodeHolds(ctx)
	if err != nil {
		return nil, false, err
	}
	all, err := s.buildTopologyNodes(ctx, costsMaxPods)
	if err != nil {
		return nil, false, err
	}
	if price := s.instancePricer(ctx); price != nil {
		attachTopologyCost(all, price)
	}
	// What pods really use counts too when it is more than they request, as on
	// the Costs page.
	usageCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	attachTopologyUsage(all, s.usage.Get(usageCtx))
	s.addRestless(ctx, all, holds)
	return heldNodes(all, holds), complete, nil
}

// addRestless adds the nodes that never go long enough without a new pod for
// Karpenter to look at them. It is extra: without it the rest still holds.
func (s *Server) addRestless(ctx context.Context, nodes []TopologyNode, holds map[string][]kubernetes.NodeHold) {
	waits, err := s.k8sClient.ConsolidateAfter(ctx)
	if err != nil || len(waits) == 0 {
		return
	}
	starts, err := s.k8sClient.PodStarts(ctx)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if wait := waits[n.NodePool]; wait > 0 {
			holds[n.Name] = append(holds[n.Name], kubernetes.RestlessHolds(starts[n.Name], wait, time.Now())...)
		}
	}
}

// heldNodes joins the nodes of Karpenter with their holds, the most expensive
// first. Nodes that are being removed are left out: they are on their way.
func heldNodes(nodes []TopologyNode, holds map[string][]kubernetes.NodeHold) []HeldNode {
	out := []HeldNode{}
	for i := range nodes {
		n := &nodes[i]
		if n.NodePool == "" || n.LeavingSince != "" {
			continue
		}
		h := HeldNode{Name: n.Name, NodePool: n.NodePool, InstanceType: n.InstanceType, CapacityType: n.CapacityType, Holds: holds[n.Name]}
		if h.Holds == nil {
			h.Holds = []kubernetes.NodeHold{}
		}
		for _, hold := range h.Holds {
			if h.Why == "" || holdWeight[hold.Kind] < holdWeight[h.Why] {
				h.Why = hold.Kind
			}
		}
		if n.CostPerHour != nil {
			month := *n.CostPerHour * hoursPerMonth
			h.CostPerMonth = &month
			if shares, ok := podShares(n); ok {
				free := 1.0
				for _, sh := range shares {
					free -= sh.held
				}
				free = month * max(free, 0)
				h.FreePerMonth = &free
			}
		}
		out = append(out, h)
	}
	cost := func(h HeldNode) float64 {
		if h.CostPerMonth == nil {
			return 0
		}
		return *h.CostPerMonth
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := cost(out[i]), cost(out[j]); a != b {
			return a > b
		}
		return out[i].Name < out[j].Name
	})
	return out
}
