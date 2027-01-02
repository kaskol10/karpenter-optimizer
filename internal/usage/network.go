package usage

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
)

// RouteTraffic is what an HTTPRoute or Ingress answered in a day through one pod
// of its gateway, as the gateway counts it.
type RouteTraffic struct {
	Namespace string // of the route
	Name      string
	Gateway   string // "namespace/pod" of Envoy or ingress-nginx
	Bytes     float64
}

// NetworkDay is the network traffic of the last 24 hours.
type NetworkDay struct {
	// Sent is the bytes each pod sent, to anywhere, keyed "namespace/pod". Pods
	// that are gone are in it. One on the network of its node has all that the
	// node sent.
	Sent map[string]float64
	// Received is the same for what came in, from anywhere.
	Received map[string]float64
	// NodesSent and NodesReceived is what went through the network cards of the
	// nodes: not what pods of one node sent each other. 0 when not measured.
	NodesSent, NodesReceived float64
	Routes                   []RouteTraffic // empty without the metrics of Envoy Gateway or ingress-nginx
}

// routeCluster is how Envoy Gateway names what a rule of a route sends to.
var routeCluster = regexp.MustCompile(`^httproute/([^/]+)/([^/]+)/`)

// networkStep is the time between two readings of the counters.
const networkStep = 2 // hours

// podTraffic leaves out the interfaces that a node has for its pods. Only pods
// on the network of the node have them, and there are hundreds.
const podTraffic = `{pod!="",interface!~"lo|(veth|eni|cali|lxc|cilium).*"}`

// nodeTraffic is of the network cards of a node: eth0, ens5, enp3s0.
const nodeTraffic = `{id="/",interface=~"(eth|en[ops])[0-9].*"}`

// highest asks for the highest value since the reading before, so that a pod
// that came and went in between is in it, such as the one of a Job.
func highest(by, metric, selector string) func(offset string) string {
	return func(offset string) string {
		return fmt.Sprintf("sum by (%s) (max_over_time(%s%s[%dh]%s))", by, metric, selector, networkStep, offset)
	}
}

// reading asks for the value at the time.
func reading(by, series string) func(offset string) string {
	return func(offset string) string { return fmt.Sprintf("sum by (%s) (%s%s)", by, series, offset) }
}

// podBytes is how much a counter of each pod grew, keyed "namespace/pod".
func (p *Prometheus) podBytes(ctx context.Context, metric string) (map[string]float64, error) {
	grown, err := p.grown(ctx, highest("namespace, pod", metric, podTraffic), "namespace", "pod")
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(grown))
	for k, bytes := range grown {
		out[k[0]+"/"+k[1]] = bytes
	}
	return out, nil
}

// nodeBytes is how much a counter of all nodes grew.
func (p *Prometheus) nodeBytes(ctx context.Context, metric string) (total float64, err error) {
	grown, err := p.grown(ctx, highest("instance, interface", metric, nodeTraffic), "instance", "interface")
	for _, bytes := range grown {
		total += bytes
	}
	return total, err
}

// Network reads what pods sent and received and routes answered in the last 24
// hours.
func (p *Prometheus) Network(ctx context.Context) (*NetworkDay, error) {
	const sent, received = "container_network_transmit_bytes_total", "container_network_receive_bytes_total"
	day := &NetworkDay{}
	var err error
	if day.Sent, err = p.podBytes(ctx, sent); err != nil {
		return nil, err
	}
	if day.Received, err = p.podBytes(ctx, received); err != nil {
		return nil, err
	}
	if day.NodesSent, err = p.nodeBytes(ctx, sent); err != nil {
		return nil, err
	}
	if day.NodesReceived, err = p.nodeBytes(ctx, received); err != nil {
		return nil, err
	}
	// Not what Envoy sends to clients: its own metrics, read by Prometheus, are
	// in that and can be most of it.
	routes, err := p.grown(ctx, reading("namespace, pod, envoy_cluster_name", `envoy_cluster_upstream_cx_rx_bytes_total{envoy_cluster_name=~"httproute/.+"}`), "namespace", "pod", "envoy_cluster_name")
	if err != nil {
		return nil, err
	}
	for k, bytes := range routes {
		if m := routeCluster.FindStringSubmatch(k[2]); m != nil && bytes > 0 {
			day.Routes = append(day.Routes, RouteTraffic{Namespace: m[1], Name: m[2], Gateway: k[0] + "/" + k[1], Bytes: bytes})
		}
	}
	// Prometheus calls the namespace of the Ingress exported_namespace when the
	// scrape has one of its own, that of the controller.
	ingresses, err := p.grown(ctx, reading("exported_namespace, namespace, ingress, controller_namespace, controller_pod", `nginx_ingress_controller_response_size_sum{ingress!=""}`),
		"exported_namespace", "namespace", "ingress", "controller_namespace", "controller_pod")
	if err != nil {
		return nil, err
	}
	for k, bytes := range ingresses {
		if bytes > 0 {
			day.Routes = append(day.Routes, RouteTraffic{Namespace: cmp.Or(k[0], k[1]), Name: k[2], Gateway: k[3] + "/" + k[4], Bytes: bytes})
		}
	}
	return day, nil
}

// counter is the values of the labels that a counter is summed by.
type counter [5]string

// grown is how much counters grew in the last 24 hours, by the given labels.
// query is given the offset of each reading. It takes one of the
// counters every networkStep hours: increase over a day would make Prometheus
// read every sample in between, which takes a small one over a minute.
func (p *Prometheus) grown(ctx context.Context, query func(offset string) string, labels ...string) (map[counter]float64, error) {
	out := map[counter]float64{}
	var later map[counter]float64
	for ago := 0; ago <= 24; ago += networkStep {
		offset := ""
		if ago > 0 {
			offset = fmt.Sprintf(" offset %dh", ago)
		}
		samples, err := p.query(ctx, query(offset))
		if err != nil && ctx.Err() == nil { // a small Prometheus is often just busy
			samples, err = p.query(ctx, query(offset))
		}
		if err != nil {
			if ago == 0 || ago == 24 || ctx.Err() != nil {
				return nil, err
			}
			continue // the next one covers its time too
		}
		if len(samples) == 0 {
			if ago == 0 {
				return out, nil // no such metric
			}
			continue // nothing was recorded then
		}
		now := make(map[counter]float64, len(samples))
		for _, s := range samples {
			var key counter
			for i, l := range labels {
				key[i] = s.Metric[l]
			}
			now[key] = s.Value
		}
		for key, end := range later {
			// One that is new since then, or began again, counted from zero.
			if start := now[key]; end >= start {
				out[key] += end - start
			} else {
				out[key] += end
			}
		}
		later = now
	}
	return out, nil
}
