package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/footprintestimate"
	"github.com/karpenter-optimizer/internal/gatewaydash"
	"github.com/karpenter-optimizer/internal/kubernetes"
)

const (
	footprintEstimateInterval = 6 * time.Hour
	// After a failed pass: BoaviztAPI may still be starting next to us.
	footprintEstimateRetry = 5 * time.Minute
	// The grid data comes from a free service that everybody shares: while it
	// is down it is asked less and less often.
	footprintEstimateRetryMax = 2 * time.Hour
)

// footprintEstimateState is the estimated footprint of the AWS nodes behind
// /footprint/estimate. collector is nil when it is not configured. It shares
// nothing with footprintState, which holds what a provider reports.
type footprintEstimateState struct {
	collector     *footprintestimate.Collector
	store         footprintestimate.Store
	storeName     string
	lifetimeYears float64

	mu          sync.Mutex
	collectedAt time.Time
	lastError   string
	nextAt      time.Time // of the next collection
	// provisional are the days after the last stored one, see
	// Collector.Provisional.
	provisional []footprintestimate.Row
}

// newFootprintEstimateState is off unless both a BoaviztAPI server and a
// Prometheus are configured.
func newFootprintEstimateState(cfg *config.Config, k8s *kubernetes.Client) *footprintEstimateState {
	st := &footprintEstimateState{lifetimeYears: cfg.FootprintEstimateLifetimeYears}
	if cfg.FootprintEstimateBoaviztaURL == "" || cfg.PrometheusURL == "" {
		return st
	}
	if st.lifetimeYears <= 0 {
		st.lifetimeYears = footprintestimate.DefaultLifetimeYears
	}
	retention := time.Duration(cfg.FootprintRetentionDays) * 24 * time.Hour
	st.store, st.storeName = footprintestimate.NewMemStore(retention), "memory"
	if dsn := cfg.FootprintDSN; dsn != "" {
		if ps, err := footprintestimate.NewPostgres(context.Background(), dsn, retention); err != nil {
			debugLog(cfg.Debug, "footprint estimate: Postgres unavailable (%v); using in-memory store\n", err)
		} else {
			st.store, st.storeName = ps, "postgres"
		}
	}
	prom := gatewaydash.NewProm(cfg.PrometheusURL)
	prom.Tenant = cfg.PrometheusTenant
	prom.Client = &http.Client{Timeout: time.Minute} // whole-day queries
	nodes := &footprintestimate.PrometheusNodes{Prometheus: prom}
	if k8s != nil {
		nodes.Live = func(ctx context.Context) (map[string]footprintestimate.NodeType, error) {
			types, err := k8s.NodeTypes(ctx)
			if err != nil {
				return nil, err
			}
			out := make(map[string]footprintestimate.NodeType, len(types))
			for name, t := range types {
				out[name] = footprintestimate.NodeType{InstanceType: t.InstanceType, Region: t.Region}
			}
			return out, nil
		}
	}
	st.collector = &footprintestimate.Collector{
		Estimator: &footprintestimate.Estimator{
			Nodes:    nodes,
			Hardware: &footprintestimate.Boavizta{URL: cfg.FootprintEstimateBoaviztaURL, LifetimeYears: st.lifetimeYears},
			Grid:     &footprintestimate.EnergyCharts{URL: cfg.FootprintEstimateGridURL},
		},
		Store:        st.store,
		BackfillDays: cfg.FootprintBackfillDays,
		Pause:        time.Second, // Energy-Charts is a free public API
	}
	return st
}

// startFootprintEstimateCollector estimates the missing days now and then
// every footprintEstimateInterval until ctx ends.
func (s *Server) startFootprintEstimateCollector(ctx context.Context) {
	st := s.footprintEstimate
	if st == nil || st.collector == nil {
		return
	}
	go func() {
		failed := 0
		for {
			days, err := st.collector.Collect(ctx)
			provisional, perr := st.collector.Provisional(ctx)
			if perr != nil {
				debugLog(s.config.Debug, "footprint estimate: provisional days: %v\n", perr)
			}
			wait := footprintEstimateInterval
			st.mu.Lock()
			st.provisional = provisional
			st.collectedAt, st.lastError = time.Now().UTC(), ""
			if err != nil {
				st.lastError = err.Error()
				wait = footprintEstimateWait(failed)
				failed++
			} else {
				failed = 0
			}
			st.nextAt = st.collectedAt.Add(wait)
			st.mu.Unlock()
			debugLog(s.config.Debug, "footprint estimate: %d days stored (error: %v)\n", days, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

// footprintEstimateWait is how long to wait after a failure, with so many right
// before it.
func footprintEstimateWait(before int) time.Duration {
	return min(footprintEstimateRetry<<min(before, 10), footprintEstimateRetryMax)
}

// FootprintEstimate is the answer of GET /footprint/estimate.
type FootprintEstimate struct {
	// Enabled is false when the estimate is not configured.
	Enabled bool   `json:"enabled"`
	From    string `json:"from"` // first UTC day, inclusive
	To      string `json:"to"`   // last UTC day, inclusive
	Store   string `json:"store"`
	// FirstDay and LastDay are the oldest and newest day held. Later days in
	// byDay are provisional.
	FirstDay    string `json:"firstDay"`
	LastDay     string `json:"lastDay"`
	CollectedAt string `json:"collectedAt,omitempty"`
	Error       string `json:"error,omitempty"`
	RetryAt     string `json:"retryAt,omitempty"` // with an error: when it is tried again
	// LifetimeYears is the hardware lifetime the manufacturing part assumes.
	LifetimeYears float64 `json:"lifetimeYears"`
	footprintestimate.Report
}

// getFootprintEstimate godoc
// @Summary      Estimated carbon footprint of the AWS nodes
// @Description  An ESTIMATE by this project, not a figure AWS reports, and never part of /footprint. Kilograms of CO2e of the cluster's AWS nodes for a range of UTC days: hardware manufacturing spread over its lifetime (Boavizta) plus electricity (Boavizta's power model at the measured CPU load, or the GPU power DCGM measured) times AWS's published PUE and the country's average grid intensity that day (calculated from generation per source, energy-charts.info, Europe only). Nodes only: no storage, network or managed services. Water (m3Water) is the servers' energy times AWS's published water usage effectiveness of the region: cooling on site only. Days whose grid data is not there yet are marked provisional and use the average grid intensity of the last week that is known. Node hours that could not be estimated are listed in notEstimated. Off (enabled=false) unless FOOTPRINT_ESTIMATE_BOAVIZTA_URL and PROMETHEUS_URL are set.
// @Tags         footprint
// @Produce      json
// @Param        month  query  string  false  "A calendar month, YYYY-MM (instead of from/to)"
// @Param        from   query  string  false  "First UTC day, YYYY-MM-DD (default: the 1st of this month)"
// @Param        to     query  string  false  "Last UTC day, YYYY-MM-DD (default: today)"
// @Success      200  {object}  FootprintEstimate
// @Failure      400  {object}  map[string]interface{}
// @Router       /footprint/estimate [get]
func (s *Server) getFootprintEstimate(c *gin.Context) {
	from, to, err := gatewayUsageRange(c.Query("month"), c.Query("from"), c.Query("to"), time.Now().UTC())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	out := FootprintEstimate{From: from, To: to, Store: "none", Report: footprintestimate.Build(nil)}
	st := s.footprintEstimate
	if st == nil || st.store == nil {
		c.JSON(http.StatusOK, out)
		return
	}
	out.Enabled, out.Store, out.LifetimeYears = true, st.storeName, st.lifetimeYears
	rows, err := st.store.Rows(from, to)
	if err != nil {
		debugLog(s.config.Debug, "footprint estimate: rows: %v\n", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if out.FirstDay, out.LastDay, err = st.store.Bounds(); err != nil {
		debugLog(s.config.Debug, "footprint estimate: bounds: %v\n", err)
	}
	st.mu.Lock()
	if !st.collectedAt.IsZero() {
		out.CollectedAt = st.collectedAt.Format(time.RFC3339)
	}
	if out.Error = st.lastError; out.Error != "" && !st.nextAt.IsZero() {
		out.RetryAt = st.nextAt.Format(time.RFC3339)
	}
	for _, r := range st.provisional {
		if r.Day >= from && r.Day <= to && r.Day > out.LastDay {
			rows = append(rows, r)
		}
	}
	st.mu.Unlock()
	out.Report = footprintestimate.Build(rows)
	c.JSON(http.StatusOK, out)
}
