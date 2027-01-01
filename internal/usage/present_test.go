package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrometheusMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := `[{"metric":{},"value":[1700000000,"12"]}]`
		if strings.Contains(r.URL.Query().Get("query"), "kubelet_volume_stats_used_bytes") {
			result = `[]`
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
	}))
	defer server.Close()
	missing, err := NewPrometheus(server.URL).Missing(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != len(Needs) || len(missing["use"]) != 0 {
		t.Errorf("missing = %v", missing)
	}
	if got := missing["volumes"]; len(got) != 1 || !strings.HasPrefix(got[0], "kubelet_volume_stats_used_bytes{") {
		t.Errorf("volumes = %v", got)
	}
}
