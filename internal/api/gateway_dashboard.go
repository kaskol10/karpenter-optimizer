package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/gatewaydash"
)

// newGatewayCounters reads LiteLLM's counters from Prometheus for the team
// dashboard and the fallback map, or returns nil without a URL. tenant is the
// X-Scope-OrgID for Grafana Mimir ("" = none).
func newGatewayCounters(url, tenant string) *gatewaydash.Counters {
	if url == "" {
		return nil
	}
	p := gatewaydash.NewProm(url)
	p.Tenant = tenant
	return gatewaydash.NewCounters(p)
}

// getGatewayDashboard godoc
// @Summary      LiteLLM team dashboard
// @Description  Spend, budget, requests, errors, spend and tokens per day, one row per API key and latency per model, from the LiteLLM metrics in Prometheus (PROMETHEUS_URL). Filters are optional; the range is 24h, 7d, 30d or month (default: since the 1st, UTC). Read a UTC day at a time, up to five minutes ago; closed days are kept. measuredSince is the first day with metrics when the range starts earlier. Panels that fail or whose metric is not exported are empty and named in `errors`.
// @Tags         serving
// @Produce      json
// @Param        team   query  string  false  "LiteLLM team alias"
// @Param        model  query  string  false  "Requested model alias"
// @Param        key    query  string  false  "API key alias"
// @Param        range  query  string  false  "24h | 7d | 30d | month"
// @Success      200  {object}  gatewaydash.Dashboard
// @Failure      400  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "PROMETHEUS_URL not set"
// @Router       /serving/gateway/dashboard [get]
func (s *Server) getGatewayDashboard(c *gin.Context) {
	if s.gatewayCounters == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"code":  "prometheus_not_configured",
			"error": "the team dashboard reads LiteLLM metrics from Prometheus: set PROMETHEUS_URL (chart value usage.prometheusUrl)",
		})
		return
	}
	f := gatewaydash.Filter{Team: c.Query("team"), Model: c.Query("model"), Key: c.Query("key"), Range: c.Query("range")}
	if err := f.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	d, err := gatewaydash.Build(ctx, s.gatewayCounters, f, time.Now())
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, gatewaydash.ErrBadRange) {
			code = http.StatusBadRequest
		}
		c.JSON(code, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, d)
}
