package usage

import (
	"context"
	"testing"
)

func TestPrometheusContainerDay(t *testing.T) {
	const labels = `"namespace":"shop","pod":"web-1","container":"web"`
	server := promServer(t, map[string]string{
		"cpu_usage_seconds_total{container!=\"\",container!=\"POD\"}[10m])))[1d:10m] offset 2d": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{` + labels + `},"value":[1,"0.25"]},{"metric":{"namespace":"shop","pod":"web-1","container":"gone"},"value":[1,"1"]}]}}`,
		"(count(up))[1d:10m] offset 2d": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"0.25"]}]}}`,
		"[1d:5m] offset 2d":             `{"status":"success","data":{"resultType":"vector","result":[{"metric":{` + labels + `},"value":[1,"1073741824"]},{"metric":{"namespace":"shop","pod":"web-1","container":"no-cpu"},"value":[1,"1"]}]}}`,
	})
	defer server.Close()
	p := NewPrometheus(server.URL)
	got, err := p.ContainerDay(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if u := got.Containers["shop/web-1/web"]; len(got.Containers) != 1 || got.Coverage != 0.25 || !near(u.CPUCores, 0.25) || !near(u.MemoryGiB, 1) {
		t.Errorf("ContainerDay = %+v", got)
	}
	server.Close()
	if _, err := p.ContainerDay(context.Background(), 0); err == nil {
		t.Error("an unreachable Prometheus is not an empty day")
	}
}
