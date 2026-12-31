package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPrometheusModelTokens(t *testing.T) {
	t.Parallel()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		q := r.URL.Query().Get("query")
		if strings.Contains(q, "vllm_omni") {
			_, _ = fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		value := map[bool]string{true: "10"}[strings.Contains(q, "count_over_time")]
		for name, v := range map[string]string{"cached": "600", ":generation": "50", "request_success": "4"} {
			if strings.Contains(q, name) {
				value = v
			}
		}
		if value == "" {
			value = "1000" // input tokens
		}
		series := func(model, v string) string {
			return fmt.Sprintf(`{"metric":{"namespace":"llm","model_name":%q,"pod":%q},"value":[1,%q]}`, model, model+"-1", v)
		}
		small := series("small", value)
		if strings.Contains(q, "request_success") {
			small = series("other", value) // small has no such counter
		}
		result := small + "," + series("big", value) + "," + series("", value)
		switch {
		case strings.Contains(q, "offset 1d"): // only one of them ran the day before
			result = series("big", value)
		case strings.Contains(q, "offset"):
			result = ""
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, result)
	}))
	defer srv.Close()
	got, err := NewPrometheus(srv.URL).ModelTokens(context.Background())
	if err != nil || len(got) != 3 || asked != 6*ModelTokenDays {
		t.Fatalf("ModelTokens() = %+v, %v after %d queries", got, err, asked)
	}
	if want := (ModelTokens{Namespace: "llm", Model: "big", Days: 2, ReplicaHours: 20, InputTokens: 2000, CachedTokens: 1200, OutputTokens: 100, Requests: 8, Pods: []string{"big-1"}, Counted: true}); !reflect.DeepEqual(got[0], want) {
		t.Errorf("big = %+v, want %+v", got[0], want)
	}
	if got[1].Counted || got[1].Days != 0 {
		t.Errorf("a model whose servers never ran = %+v", got[1])
	}
	if got[2].Days != 1 || got[2].InputTokens != 1000 || got[2].Counted {
		t.Errorf("small = %+v", got[2])
	}
	srv.Close()
	if _, err := NewPrometheus(srv.URL).ModelTokens(context.Background()); err == nil {
		t.Error("a Prometheus that does not answer is no error")
	}
}
