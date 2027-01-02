package api

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	networkTTL     = time.Hour
	networkRetry   = 5 * time.Minute
	networkKept    = 3 * time.Hour // at most, instead of a newer one with more hours missing
	networkTimeout = 10 * time.Minute
	daysPerMonth   = hoursPerMonth / 24.0 // 30.4, as hours are counted
	bytesPerGB     = 1 << 30              // as AWS bills them
	goneName       = "pods that are gone"
)

// NetworkSender is a workload and what its pods send, or receive.
type NetworkSender struct {
	Namespace string  `json:"namespace"`
	Name      string  `json:"name"`
	GBPerDay  float64 `json:"gbPerDay"`
	// pods is how many pods received it, and largestGB the most that one did.
	// Only of those that are gone.
	pods      int
	largestGB float64
}

// RouteCost is an HTTPRoute or Ingress and what it answers to the internet.
type RouteCost struct {
	Namespace    string  `json:"namespace"`
	Name         string  `json:"name"`
	GBPerDay     float64 `json:"gbPerDay"`
	CostPerMonth float64 `json:"costPerMonth"`
}

// NetworkCost is the traffic of the last 24 hours. Bytes are measured. Where
// they went is only known for routes of Envoy Gateway and Ingresses of ingress-nginx, so only those have a
// cost that counts in the totals; the others are limits.
type NetworkCost struct {
	GBPerDay float64         `json:"gbPerDay"` // sent by all pods
	Senders  []NetworkSender `json:"senders"`  // the most first
	// Receivers is what came in, from anywhere.
	Receivers      []NetworkSender `json:"receivers"`
	ReceivedPerDay float64         `json:"receivedGBPerDay"`
	// MissedHours is how many of the 24 hours could not be read: pods that came
	// and went in them are missing, so it was more.
	MissedHours int `json:"missedHours,omitempty"`
	// OutsidePerDay is the least that came from outside the cluster: what the
	// nodes received and no node sent. 0 when nodes are not measured.
	OutsidePerDay float64 `json:"outsideGBPerDay,omitempty"`
	// OutsideNAT is a month of that through a NAT gateway. The metrics do not
	// say if there is one. Not in any total.
	OutsideNAT float64 `json:"outsideNATPerMonth,omitempty"`
	// Routes are those of gateways that the internet can reach.
	Routes         []RouteCost `json:"routes"`
	InternetPerDay float64     `json:"internetGBPerDay"`
	// Exposed is workloads right behind a load balancer of the internet, without
	// the metrics of a gateway: what they sent, which may have gone there or not.
	Exposed []NetworkSender `json:"exposed,omitempty"`
	// ExposedAtMost and ZonesAtMost are a month if all of it went to the
	// internet, or all other traffic to another zone. Not in any total.
	ExposedAtMost float64 `json:"exposedAtMostPerMonth"`
	ZonesAtMost   float64 `json:"zonesAtMostPerMonth"`
	Zones         int     `json:"zones"` // that the nodes are in
	// Prices is nil when the list in use has none for traffic.
	Prices *awspricing.TransferPrices `json:"prices,omitempty"`
	// gone is what the pods that do not run now received, by workload, the most
	// first. Those of a Job that starts again and again have its name while one
	// of them runs.
	gone []NetworkSender
}

type networkReader interface {
	Network(context.Context) (*usage.NetworkDay, error)
}

// networkHistory reads the traffic in the background.
type networkHistory struct {
	reader networkReader

	mu      sync.Mutex
	day     *usage.NetworkDay
	at      time.Time // of day
	next    time.Time
	running bool
	err     error
}

// get returns what is known now, nil before the first reading, and starts
// reading when that is old.
func (h *networkHistory) get(now time.Time) (day *usage.NetworkDay, loading bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running && !now.Before(h.next) {
		h.running = true
		go h.read()
	}
	return h.day, h.day == nil && h.err == nil
}

// failed says that nothing is known because the last reading failed.
func (h *networkHistory) failed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.day == nil && h.err != nil
}

func (h *networkHistory) read() {
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	day, err := h.reader.Network(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running, h.err, h.next = false, err, time.Now().Add(networkTTL)
	if err != nil {
		log.Printf("network traffic could not be read, trying again in %s: %v", networkRetry, err)
		h.next = time.Now().Add(networkRetry) // what was read before still holds
		return
	}
	if day.MissedHours > 0 {
		log.Printf("network traffic: %d of 24 hours could not be read, trying again in %s", day.MissedHours, networkRetry)
		h.next = time.Now().Add(networkRetry)
		if h.day != nil && h.day.MissedHours < day.MissedHours && time.Since(h.at) < networkKept {
			return // what was read before says more
		}
	}
	h.day, h.at = day, time.Now()
}

// template is the name of a pod without its last part, which the pods of one
// ReplicaSet or DaemonSet share. The name may have its namespace before it.
func template(pod string) string {
	if i := strings.LastIndexByte(pod, '-'); i > strings.IndexByte(pod, '/')+1 {
		return pod[:i]
	}
	return pod
}

// buildNetwork says who sent what. Pods on the network of their node are left
// out, also those that are gone and had the name of one: each has the traffic
// of the whole node.
func buildNetwork(day *usage.NetworkDay, nodes []TopologyNode, balancers []kubernetes.LoadBalancer, prices *awspricing.TransferPrices) *NetworkCost {
	n := &NetworkCost{Senders: []NetworkSender{}, Routes: []RouteCost{}, Prices: prices, MissedHours: day.MissedHours}
	workload, onHost, zones, runs := map[string]string{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i := range nodes {
		if nodes[i].Zone != "" {
			zones[nodes[i].Zone] = true
		}
		for _, p := range nodes[i].Pods {
			runs[p.Namespace+"/"+p.Name] = true
			for _, name := range []string{p.Name, template(p.Name)} {
				key := p.Namespace + "/" + name
				workload[key] = cmp.Or(p.WorkloadName, p.Name)
				onHost[key] = onHost[key] || p.HostNetwork
			}
		}
	}
	n.Zones = len(zones)

	public := map[string]bool{} // pods and templates that the internet can reach
	for _, b := range balancers {
		if b.Internal {
			continue
		}
		for _, pod := range b.Pods {
			public[b.Namespace+"/"+pod], public[b.Namespace+"/"+template(pod)] = true, true
		}
	}
	isPublic := func(key string) bool { return public[key] || public[template(key)] }

	routed := map[string]bool{} // gateways whose routes are measured
	routes := map[[2]string]float64{}
	for _, r := range day.Routes {
		routed[r.Gateway], routed[template(r.Gateway)] = true, true
		if isPublic(r.Gateway) {
			routes[[2]string{r.Namespace, r.Name}] += r.Bytes / bytesPerGB
		}
	}
	for k, gb := range routes {
		c := RouteCost{Namespace: k[0], Name: k[1], GBPerDay: gb}
		if prices != nil {
			c.CostPerMonth = gb * daysPerMonth * prices.Internet
		}
		n.InternetPerDay += gb
		n.Routes = append(n.Routes, c)
	}

	// each calls add with the workload of each pod that is not on the network of
	// its node.
	each := func(pods map[string]float64, add func(key string, of [2]string, gb float64)) {
		for key, bytes := range pods {
			same := template(key)
			if onHost[key] || onHost[same] || bytes <= 0 {
				continue
			}
			namespace, _, _ := strings.Cut(key, "/")
			add(key, [2]string{namespace, cmp.Or(workload[key], workload[same], goneName)}, bytes/bytesPerGB)
		}
	}
	sent, exposed, received := map[[2]string]float64{}, map[[2]string]float64{}, map[[2]string]float64{}
	each(day.Sent, func(key string, of [2]string, gb float64) {
		sent[of] += gb
		n.GBPerDay += gb
		if isPublic(key) && !routed[key] && !routed[template(key)] {
			exposed[of] += gb
		}
	})
	gone := map[[2]string]NetworkSender{}
	each(day.Received, func(key string, of [2]string, gb float64) {
		received[of] += gb
		if !runs[key] {
			g := gone[of]
			gone[of] = NetworkSender{Namespace: of[0], Name: of[1], GBPerDay: g.GBPerDay + gb, pods: g.pods + 1, largestGB: max(g.largestGB, gb)}
		}
		n.ReceivedPerDay += gb
	})
	n.Senders, n.Receivers = sendersOf(sent), sendersOf(received)
	n.gone = slices.SortedFunc(maps.Values(gone), mostTraffic)
	n.OutsidePerDay = max(0, day.NodesReceived-day.NodesSent) / bytesPerGB
	var open float64
	for _, gb := range exposed {
		open += gb
	}
	if open > 0 {
		n.Exposed = sendersOf(exposed)
	}
	if prices != nil {
		n.ExposedAtMost = open * daysPerMonth * prices.Internet
		n.OutsideNAT = n.OutsidePerDay * daysPerMonth * prices.NAT
		if n.Zones > 1 {
			left := n.GBPerDay
			if day.NodesSent > 0 {
				left = day.NodesSent / bytesPerGB // not what stayed on a node
			}
			n.ZonesAtMost = left * daysPerMonth * prices.Zone * 2 // both sides pay
		}
	}
	slices.SortFunc(n.Routes, func(a, b RouteCost) int {
		return cmp.Or(cmp.Compare(b.GBPerDay, a.GBPerDay), cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name))
	})
	return n
}

func sendersOf(gb map[[2]string]float64) []NetworkSender {
	out := make([]NetworkSender, 0, len(gb))
	for k, v := range gb {
		out = append(out, NetworkSender{Namespace: k[0], Name: k[1], GBPerDay: v})
	}
	slices.SortFunc(out, mostTraffic)
	return out
}

func mostTraffic(a, b NetworkSender) int {
	return cmp.Or(cmp.Compare(b.GBPerDay, a.GBPerDay), cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name))
}

// addNetwork adds the traffic to the report, and what routes answered to the
// internet to the namespace of each.
func addNetwork(r *CostReport, n *NetworkCost) {
	r.Network = n
	for _, route := range n.Routes {
		if route.CostPerMonth <= 0 {
			continue
		}
		r.namespace(route.Namespace).InternetPerMonth += route.CostPerMonth
		r.InternetPerMonth += route.CostPerMonth
	}
	r.grow(r.InternetPerMonth)
	r.sortNamespaces()
}

// networkCost is nil until the traffic is read, or without Prometheus.
func (s *Server) networkCost(ctx context.Context, nodes []TopologyNode, balancers []kubernetes.LoadBalancer) (n *NetworkCost, loading bool) {
	day, loading := s.network.get(time.Now())
	if day == nil || len(day.Sent) == 0 {
		return nil, loading
	}
	var prices *awspricing.TransferPrices
	if s.recommender != nil {
		prices = s.recommender.TransferPrices(ctx)
	}
	return buildNetwork(day, nodes, balancers, prices), false
}

const networkTextLines = 8

// networkText says who sends the most and what is known of its cost.
func networkText(b *strings.Builder, n *NetworkCost, namespace string, money func(float64) string) {
	if n == nil {
		return
	}
	of := func(list []NetworkSender) (out []NetworkSender) {
		for _, s := range list {
			if namespace == "" || s.Namespace == namespace {
				out = append(out, s)
			}
		}
		return out
	}
	list := func(what string, rows []NetworkSender) {
		if len(rows) == 0 {
			return
		}
		total := 0.0
		for _, s := range rows {
			total += s.GBPerDay
		}
		fmt.Fprintf(b, "Network, measured in the last 24 hours: pods %s %s GB. %s is not measured. The most:\n", what, gbText(total), map[string]string{"sent": "Where to", "received": "Where from"}[what])
		for _, s := range rows[:min(len(rows), networkTextLines)] {
			fmt.Fprintf(b, "- %s/%s: %s GB a day\n", s.Namespace, s.Name, gbText(s.GBPerDay))
		}
	}
	senders, receivers := of(n.Senders), of(n.Receivers)
	if len(senders)+len(receivers) == 0 {
		return
	}
	if n.MissedHours > 0 {
		fmt.Fprintf(b, "Network: %d of the last 24 hours could not be read yet. Pods that came and went in them are missing below.\n", n.MissedHours)
	}
	list("received", receivers)
	if namespace == "" && n.OutsidePerDay > 0 {
		fmt.Fprintf(b, "At least %s GB a day came from outside the cluster, such as images and downloads: nodes received that much more than all nodes sent.", gbText(n.OutsidePerDay))
		if n.OutsideNAT > 0 {
			fmt.Fprintf(b, " If nodes reach the internet through a NAT gateway and nothing came by a VPC endpoint, a month like that costs %s. In no total.", money(n.OutsideNAT))
		}
		b.WriteString("\n")
	}
	list("sent", senders)
	if n.Prices == nil {
		b.WriteString("The price list in use has no price for traffic, so it is in no amount.\n")
		return
	}
	shown := 0
	for _, r := range n.Routes {
		if (namespace == "" || r.Namespace == namespace) && shown < networkTextLines && r.CostPerMonth >= 0.01 {
			fmt.Fprintf(b, "- route %s/%s answered %s GB a day to the internet: %s a month\n", r.Namespace, r.Name, gbText(r.GBPerDay), money(r.CostPerMonth))
			shown++
		}
	}
	if namespace == "" {
		if n.ZonesAtMost > 0 {
			fmt.Fprintf(b, "If all that left a node went to another zone it would be %s a month more: a limit, not an estimate, and in no total.\n", money(n.ZonesAtMost))
		}
		if n.ExposedAtMost > 0 {
			fmt.Fprintf(b, "Workloads right behind a public load balancer sent more, at most %s a month if all of it went to the internet. Not in any total.\n", money(n.ExposedAtMost))
		}
	}
}

func gbText(gb float64) string {
	if gb >= 10 {
		return fmt.Sprintf("%.0f", gb)
	}
	return fmt.Sprintf("%.2g", gb)
}
