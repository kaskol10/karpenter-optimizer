package usage

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestPrometheusPastDay(t *testing.T) {
	vector := func(rows string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + rows + `]}}`
	}
	const web = `"namespace":"shop","pod":"web-1"`
	answers := map[string]string{
		"count(kube_node_info)":    vector(`{"metric":{},"value":[1,"48"]}`),
		"by (node) (kube_node_in":  vector(`{"metric":{"node":"a"},"value":[1,"48"]},{"metric":{"node":"b"},"value":[1,"12"]}`),
		"kube_node_labels[1d]":     vector(`{"metric":{"node":"a","label_karpenter_sh_nodepool":"general","label_nvidia_com_gpu_count":"2"},"value":[1,"1"]},{"metric":{"node":"gone"},"value":[1,"1"]}`),
		"status_allocatable":       vector(`{"metric":{"node":"a","resource":"cpu"},"value":[1,"4"]},{"metric":{"node":"a","resource":"memory"},"value":[1,"8589934592"]},{"metric":{"node":"a","resource":"nvidia_com_gpu"},"value":[1,"2"]}`),
		"kube_pod_info":            vector(`{"metric":{` + web + `,"node":"a","created_by_kind":"ReplicaSet","created_by_name":"web-7d9c5"},"value":[1,"24"]},{"metric":{"namespace":"shop","pod":"alone","node":"b","created_by_kind":"<none>","created_by_name":"<none>"},"value":[1,"12"]},{"metric":{"namespace":"shop","pod":"done","node":"b"},"value":[1,"12"]}`),
		"kube_pod_status_phase":    vector(`{"metric":{` + web + `},"value":[1,"30"]},{"metric":{"namespace":"shop","pod":"alone"},"value":[1,"6"]}`),
		"container_resource_reque": vector(`{"metric":{` + web + `,"resource":"cpu"},"value":[1,"2"]},{"metric":{` + web + `,"resource":"nvidia_com_gpumem"},"value":[1,"1000"]}`),
		"cpu_usage_seconds_total":  vector(`{"metric":{` + web + `},"value":[1,"0.5"]}`),
		"DCGM_FI_DEV_GPU_UTIL":     vector(`{"metric":{"Hostname":"a"},"value":[1,"40"]},{"metric":{"Hostname":"gone"},"value":[1,"9"]}`),
		"memory_working_set_bytes": vector(`{"metric":{` + web + `},"value":[1,"1073741824"]}`),
	}
	server := promServer(t, answers)
	defer server.Close()
	asked := ""
	answer := server.Config.Handler
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("time")
		answer.ServeHTTP(w, r)
	})
	p := NewPrometheus(server.URL)
	end := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
	day, err := p.PastDay(context.Background(), end, []string{"karpenter.sh/nodepool", "nvidia.com/gpu.count"})
	if err != nil {
		t.Fatal(err)
	}
	if asked != "1893542399" {
		t.Errorf("asked about %q, want the last second of the day", asked)
	}
	if day.Hours != 24 || len(day.Nodes) != 2 || len(day.Pods) != 2 {
		t.Fatalf("day = %+v", day)
	}
	for _, n := range day.Nodes {
		if n.Name == "a" && (n.Share != 1 || n.Labels["karpenter.sh/nodepool"] != "general" || n.Labels["nvidia.com/gpu.count"] != "2" || n.CPUCores != 4 || n.MemoryGiB != 8 || n.GPUs != 2 || n.GPUBusy == nil || *n.GPUBusy != 40) ||
			n.Name == "b" && (n.Share != 0.25 || len(n.Labels) != 0 || n.GPUBusy != nil) {
			t.Errorf("node = %+v", n)
		}
	}
	if w := day.Pods[0]; w.Share != 0.5 || w.OwnerKind != "ReplicaSet" || w.CPUCores != 2 || w.GPUMemMiB != 1000 || w.Use == nil || w.Use.CPUCores != 0.5 || w.Use.MemoryGiB != 1 {
		t.Errorf("pod = %+v", w)
	}
	if a := day.Pods[1]; a.OwnerKind != "" || a.Use != nil || a.Share != 0.125 {
		t.Errorf("a pod without an owner or a reading, finished half of its time = %+v", a)
	}

	answers["count(kube_node_info)"] = vector("")
	if day, err := p.PastDay(context.Background(), end, nil); err != nil || day.Hours != 0 {
		t.Errorf("before Prometheus starts: %+v, %v", day, err)
	}
	server.Close()
	if _, err := p.PastDay(context.Background(), end, nil); err == nil {
		t.Error("an unreachable Prometheus is not an empty day")
	}
}
