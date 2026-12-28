package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestPrometheusTraffic(t *testing.T) {
	t.Parallel()
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		// By days ago: web is there all the time, new since yesterday, db was
		// made again two days ago under the same name.
		counters := []map[string]int{{"web": 100, "new": 9, "db": 50}, {"web": 70, "db": 40}, {"web": 65, "db": 900}, {"web": 5, "db": 800}}
		ago := 0
		if _, after, ok := strings.Cut(q, "offset "); ok {
			_, _ = fmt.Sscanf(after, "%dd", &ago)
		}
		if fail && ago == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var result []string
		if ago < len(counters) {
			for pod, v := range counters[ago] {
				result = append(result, fmt.Sprintf(`{"metric":{"namespace":"shop","pod":%q},"value":[0,"%d"]}`, pod, v))
			}
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(result, ","))
	}))
	defer srv.Close()
	got, err := NewPrometheus(srv.URL).Traffic(context.Background())
	if err != nil || len(got) != 2 || !slices.Equal(got["shop/web"], []float64{30, 5, 60}) || !slices.Equal(got["shop/db"], []float64{10}) {
		t.Errorf("Traffic() = %+v, %v", got, err)
	}
	fail = true
	if _, err := NewPrometheus(srv.URL).Traffic(context.Background()); err == nil {
		t.Error("a day that cannot be read is no error")
	}
}
