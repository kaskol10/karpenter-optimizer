package usage

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestPrometheusContainerDay(t *testing.T) {
	const labels = `"namespace":"shop","pod":"web-1","container":"web"`
	server := promServer(t, map[string]string{
		"cpu_usage_seconds_total{container!=\"\",container!=\"POD\"}[10m])))[86400s:10m]": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{` + labels + `},"value":[1,"0.25"]},{"metric":{"namespace":"shop","pod":"web-1","container":"gone"},"value":[1,"1"]}]}}`,
		"(count(up))[86400s:10m]": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"0.25"]}]}}`,
		"[86400s:5m]":             `{"status":"success","data":{"resultType":"vector","result":[{"metric":{` + labels + `},"value":[1,"1073741824"]},{"metric":{"namespace":"shop","pod":"web-1","container":"no-cpu"},"value":[1,"1"]}]}}`,
	})
	defer server.Close()
	end := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
	asked := ""
	answer := server.Config.Handler
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("time")
		answer.ServeHTTP(w, r)
	})
	p := NewPrometheus(server.URL)
	got, err := p.ContainerDay(context.Background(), end, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if u := got.Containers["shop/web-1/web"]; len(got.Containers) != 1 || got.Coverage != 0.25 || !near(u.CPUCores, 0.25) || !near(u.MemoryGiB, 1) {
		t.Errorf("ContainerDay = %+v", got)
	}
	if asked != "1893542400" {
		t.Errorf("asked about %q, want the end of the day", asked)
	}
	server.Close()
	if _, err := p.ContainerDay(context.Background(), end, time.Hour); err == nil {
		t.Error("an unreachable Prometheus is not an empty day")
	}
}
