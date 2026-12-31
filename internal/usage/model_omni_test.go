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

func TestPrometheusOmniModels(t *testing.T) {
	t.Parallel()
	fail := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		if fail != "" && strings.Contains(q, fail) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		series := func(model, pod, v string) string {
			return fmt.Sprintf(`{"metric":{"namespace":"llm","model_name":%q,"pod":%q},"value":[1,%q]}`, model, pod, v)
		}
		var result []string
		omni, hours := strings.Contains(q, "vllm_omni"), strings.Contains(q, "count_over_time")
		switch {
		case strings.Contains(q, "offset") && !strings.Contains(q, "offset 1d"):
		case omni && hours:
			result = []string{series("example/video", "video-7d9f-abcde", "12"), series("example/speech", "speech-1", "12")}
		case omni && strings.Contains(q, "latency"):
			result = []string{series("example/video", "", "90"), series("example/speech", "", "3"), series("", "", "9")}
		case omni:
			result = []string{series("example/video", "", "0"), series("example/speech", "", "7")}
		case hours:
			result = []string{series("speech", "speech-1", "12")}
		default: // the language model inside counts tokens, and no request
			result = []string{series("speech", "", map[bool]string{true: "0", false: "5"}[strings.Contains(q, "request_success")])}
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(result, ","))
	}))
	defer srv.Close()
	got, err := NewPrometheus(srv.URL).ModelTokens(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("ModelTokens() = %+v, %v", got, err)
	}
	if want := (ModelTokens{Namespace: "llm", Model: "example/video", Days: 2, ReplicaHours: 24, Requests: 180, Pods: []string{"video-7d9f-abcde"}, Counted: true, Weights: true}); !reflect.DeepEqual(got[0], want) {
		t.Errorf("video = %+v, want %+v", got[0], want)
	}
	if s := got[1]; s.Model != "speech" || s.Weights || s.ReplicaHours != 24 || s.Requests != 6 || s.InputTokens != 14 {
		t.Errorf("a server that counts in both places = %+v", s)
	}
	for _, fail = range []string{"vllm_omni", "vllm_omni:prompt"} {
		if _, err := NewPrometheus(srv.URL).ModelTokens(context.Background()); err == nil {
			t.Errorf("%s: a reading that failed is no error", fail)
		}
	}
}
