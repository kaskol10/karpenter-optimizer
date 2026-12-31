package usage

import (
	"context"
	"fmt"
	"regexp"
)

// RouteTraffic is what an HTTPRoute answered in a day through one pod of its
// gateway, as Envoy counts it.
type RouteTraffic struct {
	Namespace string // of the route
	Name      string
	Gateway   string // "namespace/pod" of Envoy
	Bytes     float64
}

// NetworkDay is the network traffic of the last 24 hours.
type NetworkDay struct {
	// Sent is the bytes each pod sent, to anywhere, keyed "namespace/pod". Pods
	// that are gone are in it, unless they lived under two hours. One on the network of its node has all that the
	// node sent.
	Sent   map[string]float64
	Routes []RouteTraffic // empty without the metrics of Envoy Gateway
}

// routeCluster is how Envoy Gateway names what a rule of a route sends to.
var routeCluster = regexp.MustCompile(`^httproute/([^/]+)/([^/]+)/`)

// networkStep is the time between two readings of the counters. A pod that
// lives shorter can be missed.
const networkStep = 2 // hours

// Network reads what pods sent and routes answered in the last 24 hours.
func (p *Prometheus) Network(ctx context.Context) (*NetworkDay, error) {
	sent, err := p.grown(ctx, `sum by (namespace, pod) (container_network_transmit_bytes_total{pod!="",interface!="lo"}`, "namespace", "pod")
	if err != nil {
		return nil, err
	}
	day := &NetworkDay{Sent: make(map[string]float64, len(sent))}
	for k, bytes := range sent {
		day.Sent[k[0]+"/"+k[1]] = bytes
	}
	// Not what Envoy sends to clients: its own metrics, read by Prometheus, are
	// in that and can be most of it.
	routes, err := p.grown(ctx, `sum by (namespace, pod, envoy_cluster_name) (envoy_cluster_upstream_cx_rx_bytes_total{envoy_cluster_name=~"httproute/.+"}`, "namespace", "pod", "envoy_cluster_name")
	if err != nil {
		return nil, err
	}
	for k, bytes := range routes {
		if m := routeCluster.FindStringSubmatch(k[2]); m != nil && bytes > 0 {
			day.Routes = append(day.Routes, RouteTraffic{Namespace: m[1], Name: m[2], Gateway: k[0] + "/" + k[1], Bytes: bytes})
		}
	}
	return day, nil
}

// grown is how much counters grew in the last 24 hours, by the given labels.
// query is a sum without its last parenthesis. It takes one reading of the
// counters every networkStep hours: increase over a day would make Prometheus
// read every sample in between, which takes a small one over a minute.
func (p *Prometheus) grown(ctx context.Context, query string, labels ...string) (map[[3]string]float64, error) {
	out := map[[3]string]float64{}
	var later map[[3]string]float64
	for ago := 0; ago <= 24; ago += networkStep {
		offset := ""
		if ago > 0 {
			offset = fmt.Sprintf(" offset %dh", ago)
		}
		samples, err := p.query(ctx, query+offset+")")
		if err != nil && ctx.Err() == nil { // a small Prometheus is often just busy
			samples, err = p.query(ctx, query+offset+")")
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
		now := make(map[[3]string]float64, len(samples))
		for _, s := range samples {
			var key [3]string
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
