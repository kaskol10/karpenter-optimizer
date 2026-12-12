package api

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/gatewayusage"
)

// gatewayUsagePricesTTL is how long the prices read from the LiteLLM config
// are reused: they change with a config deploy, not between samples.
const gatewayUsagePricesTTL = 10 * time.Minute

// gatewayUsageMaxDays bounds one query, a little over a year of days.
const gatewayUsageMaxDays = 400

// gatewayUsageState is the usage store and what the sampler remembers between
// ticks to turn cumulative counters into per-interval deltas.
type gatewayUsageState struct {
	store     gatewayusage.Store
	storeName string // "postgres" or "memory"

	mu sync.Mutex
	// last is each replica's previous snapshot. known lists every replica
	// address the sampler has been given, scraped or not: a replica that is
	// known but has no snapshot yet is only baselined, while one that is new
	// to the sampler started after it did, so its counters count from zero.
	last     map[string]gatewayusage.Snapshot
	known    map[string]bool
	prices   map[string]gatewayusage.Price
	pricesAt time.Time
}

// newGatewayUsageState opens the Postgres store when the gateway history DSN
// is set, and falls back to memory when it is not or cannot be reached: usage
// history is never a hard dependency.
func newGatewayUsageState(cfg *config.Config) gatewayUsageState {
	retention := gatewayUsageRetention()
	if dsn := cfg.GatewayHistoryDSN; dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		ps, err := gatewayusage.NewPostgres(ctx, dsn, retention)
		cancel()
		if err == nil {
			debugLog(cfg.Debug, "gateway usage: using Postgres store (retention %s)\n", retention)
			return gatewayUsageState{store: ps, storeName: "postgres"}
		}
		debugLog(cfg.Debug, "gateway usage: Postgres unavailable (%v); using in-memory store\n", err)
	}
	return gatewayUsageState{store: gatewayusage.NewMemStore(retention), storeName: "memory"}
}

// gatewayUsageRetention reads GATEWAY_USAGE_RETENTION_DAYS (default 400:
// twelve closed months next to the month in progress).
func gatewayUsageRetention() time.Duration {
	if v := os.Getenv("GATEWAY_USAGE_RETENTION_DAYS"); v != "" {
		if days, err := strconv.Atoi(v); err == nil && days > 0 {
			return time.Duration(days) * 24 * time.Hour
		}
	}
	return gatewayusage.DefaultRetention
}

// forget drops the sampler's baselines, for when the gateway is gone from the
// cluster: a later re-deploy must not be diffed against stale counters.
func (u *gatewayUsageState) forget() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.last, u.known = nil, nil
}

// deltas turns this tick's snapshots into what each replica added since its
// previous one. replicas is every address the sampler tried, usage the ones it
// could scrape.
func (u *gatewayUsageState) deltas(replicas []string, usage map[string]gatewayusage.Snapshot, now time.Time) []gatewayusage.Delta {
	u.mu.Lock()
	defer u.mu.Unlock()
	firstPass := u.known == nil
	if firstPass {
		u.known = map[string]bool{}
		u.last = map[string]gatewayusage.Snapshot{}
	}
	var out []gatewayusage.Delta
	for replica, cur := range usage {
		var prev *gatewayusage.Snapshot
		if p, ok := u.last[replica]; ok {
			prev = &p
		} else if !firstPass && !u.known[replica] {
			prev = &gatewayusage.Snapshot{}
		}
		out = append(out, gatewayusage.Diff(prev, cur, now)...)
		u.last[replica] = cur
	}
	// Forget replicas that left, and remember the ones seen.
	current := map[string]bool{}
	for _, r := range replicas {
		current[r] = true
		u.known[r] = true
	}
	for r := range u.known {
		if !current[r] {
			delete(u.known, r)
			delete(u.last, r)
		}
	}
	return out
}

// recordGatewayUsage folds one sampler tick into the usage store.
func (s *Server) recordGatewayUsage(ctx context.Context, replicas []string, usage map[string]gatewayusage.Snapshot) {
	u := &s.gatewayUsage
	if u.store == nil {
		return
	}
	deltas := u.deltas(replicas, usage, time.Now())
	if len(deltas) == 0 {
		return
	}
	gatewayusage.ApplyPrices(deltas, s.gatewayUsagePrices(ctx))
	if err := u.store.Add(deltas); err != nil {
		debugLog(s.config.Debug, "gateway usage: store add: %v\n", err)
	}
}

// gatewayUsagePrices returns the per-token prices in the LiteLLM config, or
// nil when no config is named or it cannot be read. Without prices the
// "no cache" spend equals the spend.
func (s *Server) gatewayUsagePrices(ctx context.Context) map[string]gatewayusage.Price {
	u := &s.gatewayUsage
	u.mu.Lock()
	if !u.pricesAt.IsZero() && time.Since(u.pricesAt) < gatewayUsagePricesTTL {
		defer u.mu.Unlock()
		return u.prices
	}
	u.mu.Unlock()

	var prices map[string]gatewayusage.Price
	ns, name := s.config.LiteLLMConfigMapNamespace, s.config.LiteLLMConfigMapName
	if ns != "" && name != "" && s.k8sClient != nil {
		data, err := s.k8sClient.GetConfigMapData(ctx, ns, name)
		if err != nil {
			debugLog(s.config.Debug, "gateway usage: reading the LiteLLM config: %v\n", err)
		} else if body, ok := data[s.config.LiteLLMConfigMapKey]; ok {
			if prices, err = gatewayusage.ParsePrices([]byte(body)); err != nil {
				debugLog(s.config.Debug, "gateway usage: %v\n", err)
			}
		}
	}
	u.mu.Lock()
	u.prices, u.pricesAt = prices, time.Now()
	u.mu.Unlock()
	return prices
}

// GatewayUsagePrice is a model's price in USD per million tokens.
type GatewayUsagePrice struct {
	InputPerMTok       float64 `json:"inputPerMTok"`
	CachedInputPerMTok float64 `json:"cachedInputPerMTok"`
	OutputPerMTok      float64 `json:"outputPerMTok"`
}

// GatewayUsage is the answer of GET /serving/gateway/usage.
type GatewayUsage struct {
	From string `json:"from"` // first UTC day, inclusive
	To   string `json:"to"`   // last UTC day, inclusive
	// Store is "postgres" or "memory". FirstDay is the oldest day the store
	// holds ("" when empty): a query reaching before it is incomplete.
	Store    string `json:"store"`
	FirstDay string `json:"firstDay"`
	gatewayusage.Report
	// Prices are the current LiteLLM prices of the models in ByModel. Spend
	// was recorded with the prices of its own day.
	Prices map[string]GatewayUsagePrice `json:"prices"`
}

// getGatewayUsage godoc
// @Summary      LiteLLM usage per key, model and day
// @Description  Input, cached input and output tokens, requests, failures, spend (and what it would have been with no input cached) and time to first token, for a range of UTC days, in total and grouped by API key, by requested model and by day. Read from the usage store the gateway sampler fills (Postgres when GATEWAY_HISTORY_DSN is set), never from Prometheus, so closed months stay available.
// @Tags         serving
// @Produce      json
// @Param        month      query  string  false  "A calendar month, YYYY-MM (instead of from/to)"
// @Param        from       query  string  false  "First UTC day, YYYY-MM-DD (default: the 1st of this month)"
// @Param        to         query  string  false  "Last UTC day, YYYY-MM-DD (default: today)"
// @Param        team       query  string  false  "LiteLLM team alias"
// @Param        model      query  string  false  "Requested model"
// @Param        key        query  []string  false  "API key alias (repeatable)"
// @Param        keyPrefix  query  string  false  "API key alias prefix"
// @Success      200  {object}  GatewayUsage
// @Failure      400  {object}  map[string]interface{}
// @Router       /serving/gateway/usage [get]
func (s *Server) getGatewayUsage(c *gin.Context) {
	u := &s.gatewayUsage
	from, to, err := gatewayUsageRange(c.Query("month"), c.Query("from"), c.Query("to"), time.Now().UTC())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	out := GatewayUsage{From: from, To: to, Store: "none", Prices: map[string]GatewayUsagePrice{}}
	if u.store == nil {
		out.Report = gatewayusage.Build(nil)
		c.JSON(http.StatusOK, out)
		return
	}
	out.Store = u.storeName
	rows, err := u.store.Rows(gatewayusage.Query{
		From: from, To: to,
		Team: c.Query("team"), Model: c.Query("model"),
		Keys: c.QueryArray("key"), KeyPrefix: c.Query("keyPrefix"),
	})
	if err != nil {
		debugLog(s.config.Debug, "gateway usage: rows: %v\n", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if out.FirstDay, err = u.store.FirstDay(); err != nil {
		debugLog(s.config.Debug, "gateway usage: first day: %v\n", err)
	}
	out.Report = gatewayusage.Build(rows)
	prices := s.gatewayUsagePrices(c.Request.Context())
	for _, m := range out.ByModel {
		if p, ok := prices[m.Name]; ok {
			out.Prices[m.Name] = GatewayUsagePrice{
				InputPerMTok:       p.Input * 1e6,
				CachedInputPerMTok: p.CachedInput * 1e6,
				OutputPerMTok:      p.Output * 1e6,
			}
		}
	}
	c.JSON(http.StatusOK, out)
}

// gatewayUsageRange resolves the query's days. month ("2006-01") wins over
// from/to; a month still in progress ends today. Without any, it is this
// month to date.
func gatewayUsageRange(month, from, to string, now time.Time) (string, string, error) {
	const day = "2006-01-02"
	today := now.Format(day)
	if month != "" {
		first, err := time.Parse("2006-01", month)
		if err != nil {
			return "", "", errBadUsageRange("month must be YYYY-MM")
		}
		last := first.AddDate(0, 1, -1).Format(day)
		if last > today {
			last = today
		}
		return first.Format(day), last, nil
	}
	if from == "" {
		from = now.Format("2006-01") + "-01"
	}
	if to == "" {
		to = today
	}
	f, err := time.Parse(day, from)
	if err != nil {
		return "", "", errBadUsageRange("from must be YYYY-MM-DD")
	}
	t, err := time.Parse(day, to)
	if err != nil {
		return "", "", errBadUsageRange("to must be YYYY-MM-DD")
	}
	if t.Before(f) {
		return "", "", errBadUsageRange("to is before from")
	}
	if t.Sub(f) > gatewayUsageMaxDays*24*time.Hour {
		return "", "", errBadUsageRange("the range is longer than " + strconv.Itoa(gatewayUsageMaxDays) + " days")
	}
	return from, to, nil
}

type errBadUsageRange string

func (e errBadUsageRange) Error() string { return string(e) }
