package usage

import "context"

// Need is metrics that a part of the product reads, by what has to be scraped
// for them. Each of Series is a selector: without one of them that part is not
// shown, or not right.
type Need struct {
	ID     string
	Series []string
}

// Needs are written as the queries have them, so that a metric which is there
// without the labels that are read counts as missing.
var Needs = []Need{
	{"use", []string{`container_cpu_usage_seconds_total{container!="",container!="POD"}`, `container_memory_working_set_bytes{container!="",container!="POD"}`}},
	{"network", []string{`container_network_transmit_bytes_total{pod!="",interface!="lo"}`, `container_network_receive_bytes_total{pod!="",interface!="lo"}`}},
	{"volumes", []string{`kubelet_volume_stats_used_bytes{persistentvolumeclaim!=""}`, `kubelet_volume_stats_capacity_bytes{persistentvolumeclaim!=""}`}},
	{"past", []string{`kube_node_info`, `kube_node_status_allocatable`, `kube_pod_info{node!=""}`, `kube_pod_status_phase`, `kube_pod_container_resource_requests`}},
	{"node-labels", []string{`kube_node_labels{label_node_kubernetes_io_instance_type!=""}`}},
	{"envoy", []string{`envoy_cluster_upstream_cx_rx_bytes_total{envoy_cluster_name=~"httproute/.+"}`}},
	{"nginx", []string{`nginx_ingress_controller_response_size_sum{ingress!=""}`}},
	{"gpus", []string{`DCGM_FI_DEV_GPU_UTIL`, `DCGM_FI_DEV_FB_USED`}},
}

// Missing says of each need which of its series Prometheus does not have now.
func (p *Prometheus) Missing(ctx context.Context) (map[string][]string, error) {
	out := make(map[string][]string, len(Needs))
	for _, need := range Needs {
		missing := []string{}
		for _, series := range need.Series {
			found, err := p.query(ctx, "count("+series+")")
			if err != nil {
				return nil, err
			}
			if len(found) == 0 {
				missing = append(missing, series)
			}
		}
		out[need.ID] = missing
	}
	return out, nil
}
