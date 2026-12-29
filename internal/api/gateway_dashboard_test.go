package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/gatewaydash"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubProm answers every instant query with one value and counts calls.
type stubProm struct {
	calls atomic.Int32
	err   error
}

func (p *stubProm) Query(_ context.Context, q string, _ time.Time) ([]gatewaydash.Sample, error) {
	p.calls.Add(1)
	if p.err != nil {
		return nil, p.err
	}
	if strings.Contains(q, "litellm_spend_metric") && strings.Contains(q, "[86400s]") {
		return []gatewaydash.Sample{{Metric: map[string]string{"team_alias": "search"}, Value: 7}}, nil
	}
	return nil, nil
}

func TestGatewayDashboardEndpoint(t *testing.T) {
	server := setupTestServer()
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w
	}

	server.gatewayCounters = nil
	w := get("/api/v1/serving/gateway/dashboard")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "prometheus_not_configured")

	stub := &stubProm{}
	server.gatewayCounters = gatewaydash.NewCounters(stub)
	w = get("/api/v1/serving/gateway/dashboard?team=search&range=7d")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var d gatewaydash.Dashboard
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &d))
	assert.Equal(t, "search", d.Team)
	assert.Equal(t, "7d", d.Range)
	require.NotNil(t, d.Summary.Spend)
	// The window ends at a step of 5 minutes: right after midnight UTC it is seven whole days.
	assert.Contains(t, []float64{42, 49}, *d.Summary.Spend, "six whole days in seven, or seven")

	// Another team costs no counter query.
	calls := stub.calls.Load()
	require.Equal(t, http.StatusOK, get("/api/v1/serving/gateway/dashboard?team=core&range=7d").Code)
	assert.LessOrEqual(t, stub.calls.Load()-calls, int32(20), "budgets and state, and today's part when a step passed")

	assert.Equal(t, http.StatusBadRequest, get("/api/v1/serving/gateway/dashboard?range=1y").Code)
	assert.Equal(t, http.StatusBadRequest, get("/api/v1/serving/gateway/dashboard?team="+strings.Repeat("x", 300)).Code)

	// Prometheus failing still answers, with the failed panels named.
	server.gatewayCounters = gatewaydash.NewCounters(&stubProm{err: errors.New("down")})
	w = get("/api/v1/serving/gateway/dashboard?team=other")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"summary":"down"`)
}

func TestNewGatewayCounters(t *testing.T) {
	assert.Nil(t, newGatewayCounters("", "tenant"))
	assert.NotNil(t, newGatewayCounters("http://mimir/prometheus", "prod"))
}
