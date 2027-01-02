package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPrometheusNetwork(t *testing.T) {
	t.Parallel()
	fail, busy, reads := "", 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		if fail != "" && strings.Contains(q, fail) || strings.Contains(q, "offset 16h") || strings.Contains(q, "offset 6h") && reads < busy {
			reads++
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		ago := 0
		if _, after, ok := strings.Cut(q, "offset "); ok {
			_, _ = fmt.Sscanf(after, "%dh", &ago)
		}
		var result string
		row := func(labels string, v int) {
			if result != "" {
				result += ","
			}
			result += fmt.Sprintf(`{"metric":{%s},"value":[0,"%d"]}`, labels, v)
		}
		switch {
		case ago == 12: // Prometheus was down
		case strings.Contains(q, "envoy_cluster"):
			row(`"namespace":"gateway","pod":"envoy-1","envoy_cluster_name":"httproute/shop/web/rule/0"`, 1000-10*ago)
			row(`"namespace":"gateway","pod":"envoy-1","envoy_cluster_name":"httproute/shop/quiet/rule/0"`, 7)
			row(`"namespace":"gateway","pod":"envoy-1","envoy_cluster_name":"httproute/odd"`, 1000-ago)
		case strings.Contains(q, "nginx_ingress"):
			row(`"namespace":"shop","ingress":"api","controller_namespace":"ingress","controller_pod":"nginx-1"`, 500-10*ago)
			row(`"exported_namespace":"search","namespace":"ingress","ingress":"find","controller_namespace":"ingress","controller_pod":"nginx-1"`, 500-20*ago)
			row(`"namespace":"shop","ingress":"quiet","controller_namespace":"ingress","controller_pod":"nginx-1"`, 7)
		case strings.Contains(q, `id="/"`) && strings.Contains(q, "max_over_time"):
			v := 700 - 10*ago // sent
			if strings.Contains(q, "receive") {
				v = 2000 - 50*ago
			}
			row(`"instance":"node-1","interface":"eth0"`, v)
			row(`"instance":"node-1","interface":"ens6"`, 3)
		case strings.Contains(q, "receive") && strings.Contains(q, "max_over_time"):
			row(`"namespace":"shop","pod":"web-1"`, 1000-20*ago)
			if ago == 6 { // came and went between two readings
				row(`"namespace":"shop","pod":"job-1"`, 300)
			}
		default:
			row(`"namespace":"shop","pod":"web-1"`, 1000-10*ago)
			if ago < 4 {
				row(`"namespace":"shop","pod":"new-1"`, 50-10*ago) // started at 30 or less
			}
			if ago < 6 {
				row(`"namespace":"shop","pod":"again-0"`, 5) // began again
			} else {
				row(`"namespace":"shop","pod":"again-0"`, 900)
			}
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, result)
	}))
	defer srv.Close()
	got, err := NewPrometheus(srv.URL).Network(context.Background())
	if got != nil {
		slices.SortFunc(got.Routes, func(a, b RouteTraffic) int { return strings.Compare(a.Name, b.Name) })
	}
	want := &NetworkDay{Sent: map[string]float64{"shop/web-1": 240, "shop/new-1": 50, "shop/again-0": 5},
		Received: map[string]float64{"shop/web-1": 480, "shop/job-1": 300}, MissedHours: 2, NodesSent: 240, NodesReceived: 1200, Routes: []RouteTraffic{
			{Namespace: "shop", Name: "api", Gateway: "ingress/nginx-1", Bytes: 240},
			{Namespace: "search", Name: "find", Gateway: "ingress/nginx-1", Bytes: 480},
			{Namespace: "shop", Name: "web", Gateway: "gateway/envoy-1", Bytes: 240},
		}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	// The reading in which job-1 came and went fails once, and then always.
	busy = 1
	if got, err = NewPrometheus(srv.URL).Network(context.Background()); err != nil || got.Received["shop/job-1"] != 300 || got.MissedHours != 2 {
		t.Errorf("a busy Prometheus: %+v, %v", got, err)
	}
	busy = 1000
	if got, err = NewPrometheus(srv.URL).Network(context.Background()); err != nil || got.Received["shop/job-1"] != 0 || got.Received["shop/web-1"] != 480 || got.MissedHours != 4 {
		t.Errorf("a reading that always fails: %+v, %v", got, err)
	}
	busy = 0
	for _, fail = range []string{"container_network_transmit_bytes_total{pod", "container_network_receive_bytes_total{pod", `transmit_bytes_total{id="/"`, `receive_bytes_total{id="/"`, "envoy_cluster", "nginx_ingress"} {
		if _, err := NewPrometheus(srv.URL).Network(context.Background()); err == nil {
			t.Errorf("%s: no error", fail)
		}
	}
}
