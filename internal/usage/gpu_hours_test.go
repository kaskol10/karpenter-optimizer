package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPrometheusGPUHours(t *testing.T) {
	t.Parallel()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		q := r.URL.Query().Get("query")
		// Two GPUs today and one yesterday, which came in the middle of an hour.
		a, b := `[7200,"0"],[10800,"50"]`, `[7200,"0"],[10800,"0"]`
		if strings.Contains(q, "count_over_time") {
			a, b = `[7200,"120"],[10800,"120"]`, `[7200,"60"],[10800,"120"]`
		}
		series := func(id, values string) string {
			return fmt.Sprintf(`{"metric":{"Hostname":"gpu-1","UUID":%q},"values":[%s]}`, id, values)
		}
		result := series("a", a) + "," + series("b", b)
		if strings.Contains(q, "offset") {
			result = ""
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[%s]}}`, result)
	}))
	defer srv.Close()
	got, err := NewPrometheus(srv.URL).GPUHours(context.Background())
	if err != nil || len(got) != 2 || asked != 2*GPUHourDays {
		t.Fatalf("GPUHours() = %+v, %v after %d queries", got, err, asked)
	}
	if h := got[0]; !h.At.Equal(time.Unix(3600, 0)) || h.GPUs != 1.5 || h.TopPercent != 0 {
		t.Errorf("first hour = %+v", h)
	}
	if h := got[1]; h.GPUs != 2 || h.BusyPercent != 25 || h.TopPercent != 50 {
		t.Errorf("second hour = %+v", h)
	}
	srv.Close()
	if _, err := NewPrometheus(srv.URL).GPUHours(context.Background()); err == nil {
		t.Error("a Prometheus that does not answer is no error")
	}
}
