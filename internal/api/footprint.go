package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/footprint"
	"github.com/karpenter-optimizer/internal/llmhealth"
)

// footprintInterval is how often the provider is read. Providers publish a
// day once, the day after, so a few passes a day are plenty.
const footprintInterval = 6 * time.Hour

// footprintState is the provider footprint behind /footprint. provider is
// nil when none is configured: the feature is off and nothing is stored.
type footprintState struct {
	provider  footprint.Provider
	store     footprint.Store
	storeName string // "postgres" or "memory"
	backfill  int

	mu          sync.Mutex
	collectedAt time.Time
	lastError   string
	// sampledAt is the previous GPU placement sample, and models the last
	// model each serving pod reported, kept for while it is not answering.
	sampledAt time.Time
	models    map[string]string
}

// newFootprintState reads the provider from the configuration. Scaleway is
// the only provider that reports a footprint through an API this project
// reads; without its key and organization the feature stays off.
func newFootprintState(cfg *config.Config) *footprintState {
	st := &footprintState{backfill: cfg.FootprintBackfillDays}
	if cfg.FootprintScalewaySecretKey == "" || cfg.FootprintScalewayOrganizationID == "" {
		return st
	}
	st.provider = &footprint.Scaleway{
		SecretKey:      cfg.FootprintScalewaySecretKey,
		OrganizationID: cfg.FootprintScalewayOrganizationID,
		ProjectIDs:     cfg.FootprintScalewayProjectIDs,
	}
	retention := time.Duration(cfg.FootprintRetentionDays) * 24 * time.Hour
	if dsn := cfg.FootprintDSN; dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		ps, err := footprint.NewPostgres(ctx, dsn, retention)
		cancel()
		if err == nil {
			debugLog(cfg.Debug, "footprint: using Postgres store\n")
			st.store, st.storeName = ps, "postgres"
			return st
		}
		debugLog(cfg.Debug, "footprint: Postgres unavailable (%v); using in-memory store\n", err)
	}
	st.store, st.storeName = footprint.NewMemStore(retention), "memory"
	return st
}

// startFootprintCollector reads the provider now and then every
// footprintInterval until ctx ends. It does nothing when no provider is
// configured.
func (s *Server) startFootprintCollector(ctx context.Context) {
	st := s.footprint
	if st == nil || st.provider == nil {
		return
	}
	collector := &footprint.Collector{
		Provider:     st.provider,
		Store:        st.store,
		BackfillDays: st.backfill,
		Pause:        200 * time.Millisecond,
	}
	go func() {
		ticker := time.NewTicker(footprintInterval)
		defer ticker.Stop()
		for {
			days, err := collector.Collect(ctx)
			st.mu.Lock()
			st.collectedAt = time.Now().UTC()
			st.lastError = ""
			if err != nil {
				st.lastError = err.Error()
			}
			st.mu.Unlock()
			debugLog(s.config.Debug, "footprint: %d days stored from %s (error: %v)\n", days, st.provider.Name(), err)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// recordFootprintShares folds one serving sample into the GPU time each
// model held, which is what splits the provider's GPU footprint between
// models. A no-op unless a provider is configured. interval is the
// sampler's: a much longer gap (a restart, failed passes) is not counted,
// so time nobody observed stays unattributed instead of being guessed.
func (s *Server) recordFootprintShares(ctx context.Context, health []llmhealth.PodHealth, interval time.Duration, now time.Time) {
	st := s.footprint
	if st == nil || st.provider == nil || s.k8sClient == nil {
		return
	}
	// Its own deadline: the caller's is mostly spent probing the pods.
	listCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	nodes, err := s.k8sClient.ListGPUNodes(listCtx)
	cancel()
	if err != nil {
		debugLog(s.config.Debug, "footprint: listing GPU nodes: %v\n", err)
		return
	}
	gpuNodes := make([]footprint.GPUNode, 0, len(nodes))
	for _, n := range nodes {
		gpuNodes = append(gpuNodes, footprint.GPUNode{
			Name: n.NodeName, InstanceType: n.InstanceType, Zone: n.Zone,
			GPUMemMiB: n.GPUMemTotalMiB, GPUCount: n.GPUCapacity,
		})
	}
	rows := st.sample(gpuNodes, health, interval, now)
	if len(rows) == 0 {
		return
	}
	if err := st.store.AddShares(rows); err != nil {
		debugLog(s.config.Debug, "footprint: storing GPU shares: %v\n", err)
		return
	}
	for _, r := range rows {
		debugLog(s.config.Debug, "footprint: gpu share %s %s model=%q +%.1fs\n", r.InstanceType, r.Zone, r.Model, r.Seconds)
	}
}

// footprintMaxGap is the longest time between two samples that still counts
// as observed: three intervals, and never less than five minutes, because a
// slow pass over many pods delays the next one.
func footprintMaxGap(interval time.Duration) time.Duration {
	if gap := 3 * interval; gap > 5*time.Minute {
		return gap
	}
	return 5 * time.Minute
}

// sample turns the serving pods into model pods and returns the GPU time
// since the previous sample.
func (st *footprintState) sample(nodes []footprint.GPUNode, health []llmhealth.PodHealth, interval time.Duration, now time.Time) []footprint.ShareRow {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.models == nil {
		st.models = map[string]string{}
	}
	current := map[string]bool{}
	pods := make([]footprint.ModelPod, 0, len(health))
	for _, h := range health {
		id := h.Namespace + "/" + h.Name
		current[id] = true
		if h.Model != "" {
			st.models[id] = h.Model
		}
		var mem float64
		for _, d := range h.GPUDevices {
			mem += float64(d.MemoryMiB)
		}
		pods = append(pods, footprint.ModelPod{Node: h.Node, Model: st.models[id], GPUMemMiB: mem, GPUs: h.GPURequested})
	}
	for id := range st.models {
		if !current[id] {
			delete(st.models, id)
		}
	}
	previous := st.sampledAt
	st.sampledAt = now
	if previous.IsZero() {
		return nil
	}
	elapsed := now.Sub(previous)
	if elapsed <= 0 || elapsed > footprintMaxGap(interval) {
		return nil
	}
	return footprint.Sample(nodes, pods, elapsed.Seconds(), now)
}

// Footprint is the answer of GET /footprint.
type Footprint struct {
	// Enabled is false when no provider is configured; the rest is empty.
	Enabled bool `json:"enabled"`
	// Provider is who reported the figures ("scaleway"). They are the
	// provider's own, not estimated by this project.
	Provider string `json:"provider"`
	From     string `json:"from"` // first UTC day, inclusive
	To       string `json:"to"`   // last UTC day, inclusive
	// Store is "postgres" or "memory". FirstDay and LastDay are the oldest
	// and newest day held ("" when empty): providers publish a day late, so
	// LastDay is normally yesterday or the day before.
	Store    string `json:"store"`
	FirstDay string `json:"firstDay"`
	LastDay  string `json:"lastDay"`
	// CollectedAt is when the provider was last read (RFC 3339) and Error
	// what went wrong then, if anything.
	CollectedAt string `json:"collectedAt,omitempty"`
	Error       string `json:"error,omitempty"`
	footprint.Report
	// GPUModels splits what the provider reported for the cluster's GPU
	// instance types between the models that held the GPUs, by the GPU
	// memory the scheduler gave each over time. The provider's figures are
	// unchanged; the split is this project's. nil when the cluster has no
	// recorded GPU placement.
	GPUModels *footprint.ModelReport `json:"gpuModels,omitempty"`
}

// getFootprint godoc
// @Summary      Environmental footprint reported by the cloud provider
// @Description  Carbon emissions (kg CO2e) and water use (m3) for a range of UTC days, in total and grouped by day, by product category and by SKU, as the cloud provider reports them for the account. Nothing is estimated by this project. gpuModels splits the provider's figure for the cluster's GPU instance types between the models that held the GPUs (HAMi GPU memory share over time); what no model held is reported as idle. Off (enabled=false) unless a provider is configured (FOOTPRINT_SCALEWAY_SECRET_KEY and FOOTPRINT_SCALEWAY_ORGANIZATION_ID). Read from the store a collector fills a few times a day (Postgres when FOOTPRINT_DSN or GATEWAY_HISTORY_DSN is set).
// @Tags         footprint
// @Produce      json
// @Param        month  query  string  false  "A calendar month, YYYY-MM (instead of from/to)"
// @Param        from   query  string  false  "First UTC day, YYYY-MM-DD (default: the 1st of this month)"
// @Param        to     query  string  false  "Last UTC day, YYYY-MM-DD (default: today)"
// @Success      200  {object}  Footprint
// @Failure      400  {object}  map[string]interface{}
// @Router       /footprint [get]
func (s *Server) getFootprint(c *gin.Context) {
	from, to, err := gatewayUsageRange(c.Query("month"), c.Query("from"), c.Query("to"), time.Now().UTC())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	out := Footprint{From: from, To: to, Store: "none", Report: footprint.Build(nil)}
	st := s.footprint
	if st == nil || st.provider == nil {
		c.JSON(http.StatusOK, out)
		return
	}
	out.Enabled, out.Provider, out.Store = true, st.provider.Name(), st.storeName
	rows, err := st.store.Rows(from, to)
	if err != nil {
		debugLog(s.config.Debug, "footprint: rows: %v\n", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if out.FirstDay, out.LastDay, err = st.store.Bounds(); err != nil {
		debugLog(s.config.Debug, "footprint: bounds: %v\n", err)
	}
	st.mu.Lock()
	if !st.collectedAt.IsZero() {
		out.CollectedAt = st.collectedAt.Format(time.RFC3339)
	}
	out.Error = st.lastError
	st.mu.Unlock()
	out.Report = footprint.Build(rows)
	if shares, firstDay, err := st.store.Shares(from, to); err != nil {
		debugLog(s.config.Debug, "footprint: shares: %v\n", err)
	} else if firstDay != "" {
		models := footprint.Attribute(rows, shares, st.provider.InstanceSKU)
		models.FirstDay = firstDay
		out.GPUModels = &models
	}
	c.JSON(http.StatusOK, out)
}
