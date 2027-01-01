// @title           Karpenter Optimizer API
// @version         1.0
// @description     Cost optimization tool for Karpenter NodePools. Analyzes Kubernetes cluster usage and provides AI-powered recommendations to reduce AWS EC2 costs while maintaining performance.
// @termsOfService  https://github.com/kaskol10/karpenter-optimizer

// @contact.name   Karpenter Optimizer Support
// @contact.url    https://github.com/kaskol10/karpenter-optimizer/issues
// @contact.email  support@karpenter-optimizer.io

// @license.name  Apache 2.0
// @license.url   https://www.apache.org/licenses/LICENSE-2.0.html

// @host      localhost:8080
// @BasePath  /api/v1

// @tag.name health
// @tag.description Health check endpoints

// @tag.name recommendations
// @tag.description NodePool recommendation endpoints

// @tag.name workloads
// @tag.description Kubernetes workload endpoints

// @tag.name nodepools
// @tag.description Karpenter NodePool endpoints

// @tag.name nodes
// @tag.description Kubernetes node endpoints

// @tag.name cluster
// @tag.description Cluster-wide statistics and analysis

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/karpenter-optimizer/internal/agent"
	"github.com/karpenter-optimizer/internal/alerts"
	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/gatewaydash"
	"github.com/karpenter-optimizer/internal/gatewayhistory"
	"github.com/karpenter-optimizer/internal/history"
	"github.com/karpenter-optimizer/internal/hostedprices"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/litellm"
	"github.com/karpenter-optimizer/internal/placementdurable"
	"github.com/karpenter-optimizer/internal/placementhistory"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/servingdurable"
	"github.com/karpenter-optimizer/internal/servinghistory"
	"github.com/karpenter-optimizer/internal/spotmarket"
	"github.com/karpenter-optimizer/internal/usage"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"github.com/karpenter-optimizer/internal/docs/swagger" // Swagger docs
	"k8s.io/apimachinery/pkg/api/resource"
)

// debugLog prints debug messages only if debug logging is enabled
func debugLog(debug bool, format string, args ...interface{}) {
	if debug {
		fmt.Printf(format, args...)
	}
}

type Server struct {
	router                  *gin.Engine
	config                  *config.Config
	recommender             *recommender.Recommender
	k8sClient               *kubernetes.Client
	karpenterDetected       bool
	historyStore            *history.Store
	servingHistoryStore     *servinghistory.Store
	servingDurableStore     servingdurable.Store
	gatewayHistoryStore     gatewayhistory.Store
	gatewayHistoryStoreName string
	lastGateway             map[string]gwCounter // last cumulative snapshot (for counter diffs)
	// gatewayUsage is the per-day usage per (team, API key, model) behind
	// /serving/gateway/usage, with the sampler state that feeds it.
	gatewayUsage gatewayUsageState
	// footprint is the environmental footprint the cloud provider reports
	// (carbon, water) behind /footprint. Its provider is nil when none is
	// configured.
	footprint *footprintState
	// footprintEstimate is this project's own estimate for the AWS nodes
	// behind /footprint/estimate, kept apart from what a provider reports.
	footprintEstimate *footprintEstimateState
	gwMu              sync.Mutex
	alertsManager     *alerts.Manager
	metricsMu         sync.RWMutex
	metricsSnap       *metricsSnapState
	metricsHandler    http.Handler
	// sharedLearningAgent is a process singleton for the cost-optimization
	// learning state. Constructing a new LearningAgent per request (the old
	// behavior) re-read the history file, leaked an initial learn goroutine,
	// and let concurrent requests write the same file uncoordinated.
	sharedLearningAgent *agent.LearningAgent
	learningOnce        sync.Once
	// cancelRoot cancels the background sampler contexts (history, serving,
	// gateway, alerts). It is created in NewServer and invoked by Close() on
	// graceful shutdown, so the samplers stop instead of running for the life
	// of the process.
	cancelRoot context.CancelFunc
	rootCtx    context.Context

	// hostedPrices is the daily OpenRouter price list for the Serving tab's
	// hosted comparison. Fetching starts on the first /serving request that
	// finds serving pods, so clusters without LLMs never call out.
	hostedPrices     *hostedprices.Catalog
	hostedPricesOnce sync.Once
	// spotMarket has Spot prices and interruption rates; nil when off.
	spotMarket *spotmarket.Market

	// usage reads actual pod and GPU usage for the Topology tab (display
	// only): Prometheus when PROMETHEUS_URL is set, then metrics-server.
	usage *usage.Collector

	// placementHistory records where every pod ran over the last day for
	// Topology time travel (nil when PLACEMENT_HISTORY_HOURS=0).
	placementHistory   *placementhistory.Store
	placementInterval  time.Duration
	placementWindow    time.Duration
	placementReasonErr sync.Once
	placementDurable   placementdurable.Store
	placementWriteErr  sync.Once

	// gatewayCounters answers the Gateway team dashboard and the fallbacks
	// taken from Prometheus (nil without PROMETHEUS_URL).
	gatewayCounters *gatewaydash.Counters
	// gatewayRouting caches the LiteLLM routing config and the fallbacks
	// taken, for the Gateway page's fallback map.
	gatewayRouting gatewayRoutingCache

	savings    savingsCache
	savingsAll allSavingsCache
	attention  attentionCache

	// volumeUsage reads how full volumes are; nil without PROMETHEUS_URL.
	volumeUsage volumeReader
	storage     storageCache
	// metrics says which metrics are there; nil without PROMETHEUS_URL.
	metrics metricFinder
	sources sourcesCache
	costs   costsCache

	// costHistory keeps the cost per day; costHistoryDurable is false when a
	// restart loses it.
	costHistory        costhistory.Store
	costHistoryDurable bool
	costRetention      costhistory.Retention

	// usageHistory is what containers used over days; nil without PROMETHEUS_URL.
	usageHistory *usageHistory
	requests     requestsCache
	// traffic is what pods received over days; nil without PROMETHEUS_URL.
	traffic *trafficHistory
	// network is what pods and routes sent; nil without PROMETHEUS_URL.
	network *networkHistory
	// gpuHistory is how much the GPUs worked by hour; nil without PROMETHEUS_URL.
	gpuHistory *gpuHistory
	// modelTokens is what the model servers did; nil without PROMETHEUS_URL.
	modelTokens *modelTokenHistory
}

// learningAgent returns the process-wide LearningAgent, constructing it (once)
// on first use. The history file comes from AGENT_HISTORY_FILE.
func (s *Server) learningAgent() *agent.LearningAgent {
	s.learningOnce.Do(func() {
		l, err := agent.NewLearningAgent(s.config.AgentHistoryFile)
		if err != nil {
			log.Printf("Warning: Failed to initialize learning agent: %v", err)
			return
		}
		s.sharedLearningAgent = l
	})
	return s.sharedLearningAgent
}

// CloseAgentState shuts down the learning agent (cancels its initial
// background learning pass if it has not started). Called on graceful shutdown.
func (s *Server) CloseAgentState() {
	if s.sharedLearningAgent != nil {
		s.sharedLearningAgent.Close()
	}
}

func NewServer(cfg *config.Config) *Server {
	if cfg == nil {
		cfg = config.Load()
	}

	r := gin.Default()

	// CORS: same-origin by default (nginx serves the SPA + API). Only
	// CORS_ALLOWED_ORIGIN deployments get headers — never wildcard+credentials.
	r.Use(corsMiddleware(corsAllowedOrigin()))

	// Initialize Kubernetes client
	// Always try to initialize (will use provided kubeconfig, context, or default locations)
	var k8sClient *kubernetes.Client
	k8sClient, err := kubernetes.NewClientWithDebug(cfg.KubeconfigPath, cfg.KubeContext, cfg.Debug)
	if err != nil {
		// Log error but continue without Kubernetes client
		// This allows the server to start without cluster access
		debugLog(cfg.Debug, "Warning: Failed to initialize Kubernetes client: %v\n", err)
		debugLog(cfg.Debug, "Kubernetes features will be disabled. Check KUBECONFIG and KUBE_CONTEXT settings.\n")
		if cfg.KubeconfigPath != "" {
			debugLog(cfg.Debug, "  Attempted kubeconfig path: %s\n", cfg.KubeconfigPath)
		}
		if cfg.KubeContext != "" {
			debugLog(cfg.Debug, "  Attempted context: %s\n", cfg.KubeContext)
		}
		k8sClient = nil
	} else {
		debugLog(cfg.Debug, "Successfully connected to Kubernetes cluster\n")
		if cfg.KubeContext != "" {
			debugLog(cfg.Debug, "  Using context: %s\n", cfg.KubeContext)
		}
	}

	rec := recommender.NewRecommender(cfg)
	spotMarketURL := cfg.SpotMarketURL
	if cfg.OnScaleway() {
		spotMarketURL = "" // EC2 only
	}
	spotMarket, err := spotmarket.New(spotMarketURL, cfg.AWSRegion)
	if err != nil {
		log.Printf("Warning: %v; Spot prices are estimated", err)
	}
	if spotMarket != nil {
		rec.SetSpotMarket(spotMarket)
	}
	karpenterDetected := false
	if k8sClient != nil {
		rec.SetK8sClient(k8sClient)

		// Detect whether Karpenter is installed. Cached for the process lifetime.
		detectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		karpenterDetected = k8sClient.HasKarpenter(detectCtx)
		cancel()
		if karpenterDetected {
			debugLog(cfg.Debug, "Karpenter detected in cluster\n")
		} else {
			debugLog(cfg.Debug, "Karpenter not detected in cluster\n")
		}
	}

	// Initialize the gateway history store: durable Postgres when
	// GATEWAY_HISTORY_DSN is set, in-memory otherwise. Never fatal.
	gwStore, gwStoreName, gwErr := initGatewayHistoryStore(cfg)
	if gwErr != nil {
		debugLog(cfg.Debug, "gateway history: %v\n", gwErr)
	}

	// Durable serving history (raw per-pod samples, 7d retention) when a DSN
	// is configured. The in-memory serving store keeps a matching window so
	// the fast path can serve the full 7d while the durable store catches up.
	servStore := initServingDurableStore(cfg)
	servingWindow := historyWindowFromEnv()
	if servStore != nil {
		servingWindow = 7 * 24 * time.Hour
	}

	server := &Server{
		router:                  r,
		config:                  cfg,
		recommender:             rec,
		k8sClient:               k8sClient,
		karpenterDetected:       karpenterDetected,
		historyStore:            history.New(historyWindowFromEnv()),
		servingHistoryStore:     servinghistory.New(servingWindow),
		servingDurableStore:     servStore,
		gatewayHistoryStore:     gwStore,
		gatewayHistoryStoreName: gwStoreName,
		gatewayUsage:            newGatewayUsageState(cfg),
		footprint:               newFootprintState(cfg),
		footprintEstimate:       newFootprintEstimateState(cfg, k8sClient),
		alertsManager:           newAlertsManager(cfg),
		spotMarket:              spotMarket,
		hostedPrices:            hostedprices.New(hostedprices.DefaultURL),
		usage:                   newUsageCollector(cfg, k8sClient),
		placementInterval:       placementIntervalFromEnv(),
		gatewayCounters:         newGatewayCounters(cfg.PrometheusURL, cfg.PrometheusTenant),
		placementWindow:         placementWindowFromEnv(),
	}
	if server.usage != nil {
		rec.SetUsageSource(server.usage)
	}
	if cfg.PrometheusURL != "" {
		prom := usage.NewPrometheus(cfg.PrometheusURL)
		prom.Tenant = cfg.PrometheusTenant
		server.volumeUsage = prom
		server.metrics = prom
		server.usageHistory = &usageHistory{reader: prom, store: newUsageDayStore(cfg)}
		server.traffic = &trafficHistory{reader: prom}
		server.network = &networkHistory{reader: prom}
		server.gpuHistory = &gpuHistory{reader: prom, recorded: server.recordedGPUPrice}
		server.modelTokens = &modelTokenHistory{reader: prom}
	}
	if k8sClient != nil && server.placementWindow > 0 {
		server.placementHistory = placementhistory.New(server.placementWindow, placementKeyEvery)
		server.placementDurable = initPlacementDurable(cfg, server.placementHistory, server.placementWindow)
	}

	// Root cancellable context for all background samplers. Created here so
	// Close() can stop them on graceful shutdown instead of letting them run
	// for the process lifetime (which also leaked samplers in tests).
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	server.cancelRoot = cancelRoot
	server.rootCtx = rootCtx
	go spotMarket.Run(rootCtx)

	// Configure the process-wide LiteLLM gateway prober with the metrics
	// auth key (empty = unauthenticated).
	litellmProber = litellm.NewProber(cfg.LiteLLMMetricsAPIKey)
	server.setupRoutes()
	server.setupMCP()
	server.initMetrics()

	if cfg.APIAuthToken == "" {
		log.Println("Warning: API_AUTH_TOKEN is not set — the API has no authentication. Do not expose it beyond a trusted network.")
	}

	// Sample cluster usage and serving pod health into the history stores for
	// trend sparklines. Both samplers run on the same interval. They all honor
	// rootCtx so Close() stops them.
	if k8sClient != nil {
		server.startHistorySampler(rootCtx)
		server.startServingHistorySampler(rootCtx)
		server.startGatewayHistorySampler(rootCtx)
		server.startAlertsSampler(rootCtx)
		server.startPlacementSampler(rootCtx)
		server.costHistory, server.costRetention, server.costHistoryDurable = newCostHistory(cfg)
		server.startCostSampler(rootCtx)
		server.startCostFill(rootCtx)
		server.startUsageDays(rootCtx)
		// The first reading is the slow one: start it before anybody asks.
		go func() {
			server.usage.Get(rootCtx)
			// After the use: sizes worked out without it are only by requests.
			server.keepSized(rootCtx, savingsEvery)
		}()
		_, _, _ = server.traffic.get(time.Now())
	}
	// The provider footprint needs no cluster access: a no-op unless a
	// provider is configured.
	server.startFootprintCollector(rootCtx)
	server.startFootprintEstimateCollector(rootCtx)

	return server
}

// Close releases process resources on graceful shutdown: it stops the
// background samplers (via the root context) and closes the durable history
// store pools (Postgres/CNPG). It is idempotent and safe to call on a server
// whose samplers never started.
func (s *Server) Close() {
	if s.cancelRoot != nil {
		s.cancelRoot()
	}
	if s.servingDurableStore != nil {
		if err := s.servingDurableStore.Close(); err != nil {
			log.Printf("warning: close serving durable store: %v", err)
		}
	}
	if s.placementDurable != nil {
		if err := s.placementDurable.Close(); err != nil {
			log.Printf("warning: close placement durable store: %v", err)
		}
	}
	if s.gatewayUsage.store != nil {
		if err := s.gatewayUsage.store.Close(); err != nil {
			log.Printf("warning: close gateway usage store: %v", err)
		}
	}
	if s.costHistory != nil {
		if err := s.costHistory.Close(); err != nil {
			log.Printf("warning: close cost history: %v", err)
		}
	}
	if s.usageHistory != nil && s.usageHistory.store != nil {
		s.usageHistory.store.Close()
	}
	if s.footprint != nil && s.footprint.store != nil {
		if err := s.footprint.store.Close(); err != nil {
			log.Printf("warning: close footprint store: %v", err)
		}
	}
	if s.footprintEstimate != nil && s.footprintEstimate.store != nil {
		if err := s.footprintEstimate.store.Close(); err != nil {
			log.Printf("warning: close footprint estimate store: %v", err)
		}
	}
	if s.gatewayHistoryStore != nil {
		if err := s.gatewayHistoryStore.Close(); err != nil {
			log.Printf("warning: close gateway history store: %v", err)
		}
	}
	// Stop the learning agent's initial background pass if it has not started.
	s.CloseAgentState()
}

// newAlertsManager constructs the alerts engine. It persists to the file named
// by ALERTS_STATE_FILE (default /tmp/karpenter-optimizer-alerts.json) so
// firing state survives a restart. On first run (no state file) it seeds the
// config from the ALERTS_ENABLED / ALERTS_URLS env vars so the chart can wire
// channels without the API. A later API PUT owns the config thereafter.
func newAlertsManager(cfg *config.Config) *alerts.Manager {
	stateFile := os.Getenv("ALERTS_STATE_FILE")
	if stateFile == "" {
		stateFile = "/tmp/karpenter-optimizer-alerts.json"
	}
	m := alerts.NewManager(stateFile)
	if _, err := os.Stat(stateFile); err != nil && os.IsNotExist(err) {
		if seed := alertsConfigFromEnv(); seed != nil {
			if werr := m.UpdateConfig(*seed); werr != nil && cfg.Debug {
				debugLog(true, "alerts: failed to seed env config: %v\n", werr)
			}
		}
	}
	if cfg.Debug {
		debugLog(true, "alerts: state file %s\n", stateFile)
	}
	return m
}

// alertsConfigFromEnv builds an alerts config from ALERTS_ENABLED and
// ALERTS_URLS. ALERTS_URLS is a comma-separated list of channels, each
// "type=url" (type one of ntfy/discord/slack/webhook) or a bare URL (webhook).
// Returns nil when nothing is set.
func alertsConfigFromEnv() *alerts.Config {
	enabled := os.Getenv("ALERTS_ENABLED")
	urls := os.Getenv("ALERTS_URLS")
	if enabled != "true" && enabled != "1" && urls == "" {
		return nil
	}
	cfg := alerts.DefaultConfig()
	cfg.Enabled = enabled == "true" || enabled == "1"
	for _, part := range strings.Split(urls, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		ch := alerts.ChannelConfig{URL: part, Type: "webhook"}
		if eq := strings.Index(part, "="); eq > 0 {
			typeName := strings.ToLower(strings.TrimSpace(part[:eq]))
			urlPart := strings.TrimSpace(part[eq+1:])
			switch typeName {
			case "ntfy", "discord", "slack", "webhook":
				ch.Type = typeName
				ch.URL = urlPart
			}
		}
		if ch.URL != "" {
			cfg.Channels = append(cfg.Channels, ch)
		}
	}
	return &cfg
}

func (s *Server) setupRoutes() {
	// Swagger UI endpoint with dynamic host detection
	// Accessible at /api/swagger/index.html
	// When accessed through ingress, Swagger UI will automatically use the request host
	s.router.GET("/api/swagger/*any", func(c *gin.Context) {
		// Handle /doc.json specifically for dynamic host injection
		if c.Param("any") == "/doc.json" {
			// Detect scheme from request (http or https)
			scheme := "http"
			if c.Request.TLS != nil {
				scheme = "https"
			} else if proto := c.GetHeader("X-Forwarded-Proto"); proto == "https" {
				scheme = "https"
			}

			// Get host from request (works with ingress via X-Forwarded-Host or Host header)
			host := c.GetHeader("X-Forwarded-Host")
			if host == "" {
				host = c.Request.Host
			}

			// Get the Swagger spec using swag
			swaggerInfo := swagger.SwaggerInfo.ReadDoc()

			// Parse JSON to modify host dynamically
			var swaggerSpec map[string]interface{}
			if err := json.Unmarshal([]byte(swaggerInfo), &swaggerSpec); err == nil {
				// Update host in spec
				swaggerSpec["host"] = host
				swaggerSpec["schemes"] = []string{scheme}

				// Return modified spec
				c.Header("Content-Type", "application/json")
				c.JSON(200, swaggerSpec)
				return
			}

			// Fallback: return original spec if parsing fails
			c.Header("Content-Type", "application/json")
			c.String(200, swaggerInfo)
			return
		}

		// For all other Swagger UI paths (index.html, etc.)
		// Detect scheme from request
		scheme := "http"
		if c.Request.TLS != nil {
			scheme = "https"
		} else if proto := c.GetHeader("X-Forwarded-Proto"); proto == "https" {
			scheme = "https"
		}

		// Get host from request
		host := c.GetHeader("X-Forwarded-Host")
		if host == "" {
			host = c.Request.Host
		}

		// Build dynamic Swagger doc URL based on request
		swaggerURL := fmt.Sprintf("%s://%s/api/swagger/doc.json", scheme, host)

		// Wrap handler with dynamic URL
		handler := ginSwagger.WrapHandler(swaggerFiles.Handler, ginSwagger.URL(swaggerURL))
		handler(c)
	})

	api := s.router.Group("/api/v1")
	// /health is always open: k8s liveness/readiness probes cannot carry an
	// Authorization header. Every other route is behind the shared bearer
	// token when API_AUTH_TOKEN is set (opt-in hardening; empty = open, as
	// before).
	api.GET("/health", s.healthCheck)

	protected := api
	if s.config.APIAuthToken != "" {
		protected = api.Group("")
		protected.Use(bearerAuthMiddleware(s.config.APIAuthToken, "API_AUTH_TOKEN"))
	}
	{
		protected.GET("/config", s.getConfig)
		protected.POST("/analyze", s.analyzeWorkloads)
		protected.GET("/recommendations", s.getRecommendations)
		protected.POST("/recommendations", s.generateRecommendations)
		protected.GET("/metrics/workload", s.getWorkloadMetrics)
		protected.POST("/metrics/workloads", s.getWorkloadsMetrics)
		protected.GET("/namespaces", s.listNamespaces)
		protected.GET("/workloads", s.listWorkloads)
		protected.GET("/workloads/all", s.listAllWorkloads)
		protected.GET("/workloads/:namespace/:name", s.getWorkload)
		protected.GET("/nodepools", s.listNodePools)
		protected.GET("/nodepools/:name", s.getNodePool)
		protected.GET("/nodepools/recommendations", s.getNodePoolRecommendations)
		protected.GET("/disruptions", s.getNodeDisruptions)
		protected.GET("/disruptions/recent", s.getRecentNodeDeletions)
		protected.GET("/disruptions/holds", s.getNodeHolds)
		protected.GET("/nodes", s.getNodesWithUsage)
		protected.GET("/topology", s.getTopology)
		protected.GET("/topology/history", s.getTopologyHistory)
		protected.GET("/topology/events", s.getTopologyEvents)
		protected.GET("/cluster/summary", s.getClusterSummary)
		protected.GET("/attention", s.getAttention)
		protected.GET("/savings", s.getSavings)
		protected.GET("/savings/all", s.getAllSavings)
		protected.GET("/storage", s.getStorage)
		protected.GET("/sources", s.getSources)
		protected.GET("/costs", s.getCosts)
		protected.GET("/costs/history", s.getCostHistory)
		protected.GET("/costs/spent", s.getCostSpent)
		protected.GET("/costs/gpu-hours", s.getGPUHours)
		protected.GET("/requests", s.getRequests)
		protected.GET("/history", s.getHistory)
		protected.GET("/footprint", s.getFootprint)
		protected.GET("/footprint/estimate", s.getFootprintEstimate)
		protected.GET("/footprint/workloads", s.getFootprintWorkloads)
		protected.GET("/serving", s.getServing)
		protected.GET("/serving/gateway", s.getServingGateway)
		protected.GET("/serving/gateway/history", s.getServingGatewayHistory)
		protected.GET("/serving/gateway/usage", s.getGatewayUsage)
		protected.GET("/serving/gateway/dashboard", s.getGatewayDashboard)
		protected.GET("/serving/gateway/routing", s.getGatewayRouting)
		protected.GET("/serving/history", s.getServingHistory)
		protected.GET("/recommendations/cluster-summary", s.getRecommendationsFromClusterSummary)
		protected.GET("/recommendations/cluster-summary/stream", s.getRecommendationsFromClusterSummarySSE)

		// Karpenter log analysis
		protected.POST("/karpenter/logs/analyze", s.analyzeKarpenterLog)
		protected.GET("/karpenter/pods", s.getKarpenterPods)
		protected.GET("/karpenter/logs", s.getKarpenterLogs)

		// Generic log explorer (any pod in the cluster)
		protected.GET("/pods", s.listPods)
		protected.GET("/pods/logs", s.getPodLogs)
		protected.POST("/logs/analyze", s.analyzeLog)

		// Agent endpoints
		protected.GET("/agent/cost-optimization", s.getCostOptimizationRecommendations)
		protected.POST("/agent/outcomes", s.recordOptimizationOutcome)
		protected.GET("/agent/learning/stats", s.getLearningStats)
		protected.GET("/agent/learning/history", s.getOptimizationHistory)

		// Alerting
		protected.GET("/alerts/config", s.getAlertsConfig)
		protected.GET("/alerts/status", s.getAlertsStatus)
		protected.PUT("/alerts/config", s.putAlertsConfig)
		protected.POST("/alerts/test", s.testAlerts)
	}
}

// startAlertsSampler evaluates the alerting conditions on the history interval
// and delivers any new transitions to the configured channels. It reuses data
// the server already samples (see buildAlertSnapshot). No-op when disabled or
// no k8s client.
func (s *Server) startAlertsSampler(ctx context.Context) {
	if s.k8sClient == nil || s.alertsManager == nil {
		return
	}
	interval := historyIntervalFromEnv()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.tickAlerts()
			}
		}
	}()
}

// tickAlerts builds a snapshot, evaluates conditions, and persists state.
func (s *Server) tickAlerts() {
	if s.alertsManager == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Fetch disruptions once per tick; both the alert snapshot and the
	// /metrics disruption gauges read this same list.
	disruptions := s.fetchDisruptionsForTick(ctx)

	snap := s.buildAlertSnapshot(ctx, disruptions)
	transitions := s.alertsManager.Tick(ctx, snap)
	if len(transitions) > 0 && s.config.Debug {
		for _, tr := range transitions {
			debugLog(true, "alerts: %s %q (%s)\n", tr.Status, tr.Title, tr.Severity)
		}
	}

	// Disruption gauges for /metrics (no-op when the exporter is off).
	if metricsEnabled() {
		s.enrichDisruptionsWithCost(ctx, disruptions)
		s.recordDisruptionMetrics(disruptions)
	}
}

// fetchDisruptionsForTick returns the live disruption list, or nil when it
// cannot be fetched (the tick proceeds without disruption data).
func (s *Server) fetchDisruptionsForTick(ctx context.Context) []kubernetes.NodeDisruptionInfo {
	if s.k8sClient == nil {
		return nil
	}
	disruptions, err := s.k8sClient.GetNodeDisruptions(ctx, 24)
	if err != nil {
		debugLog(s.config.Debug, "alerts: failed to list disruptions: %v\n", err)
		return nil
	}
	return disruptions
}

func (s *Server) Run(addr string) error {
	return s.router.Run(addr)
}

// RunContext serves HTTP on addr and, when ctx is canceled (SIGINT/SIGTERM),
// gracefully drains in-flight requests (up to a 10s deadline) and releases
// process resources via Close(). It returns nil on a clean shutdown.
func (s *Server) RunContext(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.router}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		debugLog(s.config.Debug, "shutdown: draining in-flight requests (10s deadline)\n")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		s.Close()
		return shutdownErr
	case err := <-errCh:
		s.Close()
		return err
	}
}

// HealthCheck godoc
// @Summary      Health check
// @Description  Check API health and service status
// @Tags         health
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Health status"
// @Router       /health [get]
func (s *Server) healthCheck(c *gin.Context) {
	health := gin.H{
		"status":  "healthy",
		"service": "karpenter-optimizer",
	}

	// Add Kubernetes client status
	if s.k8sClient != nil {
		health["kubernetes"] = "connected"
	} else {
		health["kubernetes"] = "not configured"
	}

	// Only whether it is set: GET /sources says if it answers.
	health["prometheus"] = "not configured"
	if s.metrics != nil {
		health["prometheus"] = "configured"
	}

	c.JSON(200, health)
}

// GetConfig godoc
// @Summary      Get configuration
// @Description  Get current API configuration including Kubernetes, Ollama, and AWS settings
// @Tags         health
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Configuration"
// @Router       /config [get]
func (s *Server) getConfig(c *gin.Context) {
	awsPricing, provider, location := "enabled", "aws", s.config.AWSRegion
	if s.config.OnScaleway() {
		awsPricing, provider, location = "disabled", "scaleway", s.config.ScalewayZone
	}
	config := gin.H{
		"kubernetes": gin.H{
			"connected":      s.k8sClient != nil,
			"kubeconfigPath": s.config.KubeconfigPath,
			"kubeContext":    s.config.KubeContext,
		},
		"karpenter": gin.H{
			"detected": s.hasKarpenter(),
		},
		"llm": gin.H{
			"provider":   s.config.LLMProvider,
			"url":        s.config.LLMURL,
			"model":      s.config.LLMModel,
			"configured": s.config.LLMURL != "",
			"hasApiKey":  s.config.LLMAPIKey != "",
		},
		"ollama": gin.H{
			"url":        s.config.OllamaURL,
			"model":      s.config.OllamaModel,
			"configured": s.config.OllamaURL != "",
			"note":       "Legacy configuration (for backward compatibility)",
		},
		"api": gin.H{
			"port": s.config.APIPort,
		},
		// Whose price list the costs come from.
		"pricing": gin.H{
			"provider": provider,
			"location": location, // AWS region or Scaleway zone
			"currency": recommender.Currency(s.config),
		},
		"aws": gin.H{
			"pricingApi": awsPricing,
			"region":     s.config.AWSRegion,
			"currency":   recommender.Currency(s.config),
		},
	}

	c.JSON(200, config)
}

// AnalyzeWorkloads godoc
// @Summary      Analyze workloads
// @Description  Analyze provided workloads and get NodePool recommendations
// @Tags         recommendations
// @Accept       json
// @Produce      json
// @Param        workloads  body      WorkloadRequest  true  "Workloads to analyze"
// @Success      200        {object}  map[string]interface{}  "Recommendations"
// @Failure      400        {object}  map[string]interface{}  "Bad request"
// @Router       /analyze [post]
func (s *Server) analyzeWorkloads(c *gin.Context) {
	var req struct {
		Workloads []WorkloadRequest `json:"workloads"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}

	workloads := make([]recommender.Workload, len(req.Workloads))
	for i, w := range req.Workloads {
		// Use CPU/Memory from request, or default to requests if limits not provided
		cpu := w.CPU
		memory := w.Memory
		if cpu == "" {
			cpu = w.CPURequest
		}
		if memory == "" {
			memory = w.MemoryRequest
		}

		workloads[i] = recommender.Workload{
			Name:          w.Name,
			Namespace:     w.Namespace,
			CPU:           cpu,
			Memory:        memory,
			GPU:           w.GPU,
			Labels:        w.Labels,
			CPURequest:    w.CPURequest,
			MemoryRequest: w.MemoryRequest,
		}
	}

	recommendations := s.recommender.Analyze(workloads)

	c.JSON(200, gin.H{
		"recommendations": recommendations,
	})
}

// hasKarpenter is true when the cluster has NodePools. The answer from startup
// is used when there was one; otherwise the cluster is asked again.
func (s *Server) hasKarpenter() bool {
	if s.karpenterDetected {
		return true
	}
	if s.k8sClient == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.k8sClient.HasKarpenter(ctx)
}

// karpenterRequired returns true (aborting the request with a 503
// karpenter_not_found) when the handler depends on Karpenter NodePool CRDs and
// Karpenter is not installed in the cluster.
func (s *Server) karpenterRequired(c *gin.Context) bool {
	if s.hasKarpenter() {
		return true
	}
	c.AbortWithStatusJSON(503, gin.H{
		"error": "Karpenter is not installed in this cluster",
		"code":  "karpenter_not_found",
	})
	return false
}

// GetRecommendations godoc
// @Summary      Get NodePool recommendations
// @Description  Get cost-optimized NodePool recommendations based on actual cluster usage and node capacity
// @Tags         recommendations
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Recommendations with cluster cost analysis"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /recommendations [get]
func (s *Server) getRecommendations(c *gin.Context) {
	// Use NodePool-based recommendations (based on actual node capacity)
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if !s.karpenterRequired(c) {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	// Get NodePools with actual node data
	nodePools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Generate recommendations based on actual node capacity
	recommendations, err := s.recommender.GenerateRecommendationsFromNodePools(ctx, nodePools, nil)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Calculate cluster-wide costs
	// Since recommendations now includes all NodePools, we can sum directly
	var currentClusterCost, recommendedClusterCost float64
	costUnknown := false
	for _, rec := range recommendations {
		currentClusterCost += rec.CurrentCost
		recommendedClusterCost += rec.RecommendedCost
		if rec.CurrentCostUnknown {
			costUnknown = true
		}
	}

	c.JSON(200, gin.H{
		"recommendations": recommendations,
		"count":           len(recommendations),
		"clusterCost": gin.H{
			"current":     currentClusterCost,
			"recommended": recommendedClusterCost,
			"savings":     currentClusterCost - recommendedClusterCost,
			"costUnknown": costUnknown,
			"currency":    recommender.Currency(s.config),
		},
		"note": "Recommendations based on actual NodePool capacity and node usage data",
	})
}

// GetRecommendationsFromClusterSummarySSE godoc
// @Summary      Get cluster recommendations with SSE progress
// @Description  Get NodePool recommendations with Server-Sent Events for real-time progress updates
// @Tags         recommendations
// @Accept       json
// @Produce      text/event-stream
// @Success      200  {string}  text/event-stream  "SSE stream with progress and recommendations"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /recommendations/cluster-summary/stream [get]
// getRecommendationsFromClusterSummarySSE generates recommendations with Server-Sent Events for progress updates
func (s *Server) getRecommendationsFromClusterSummarySSE(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	defer cancel()

	// Set up SSE headers
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // Disable nginx buffering

	// Send initial connection message
	c.SSEvent("progress", gin.H{"message": "Connecting...", "progress": 0.0})
	c.Writer.Flush()

	if !s.hasKarpenter() {
		c.SSEvent("error", gin.H{
			"error": "Karpenter is not installed in this cluster",
			"code":  "karpenter_not_found",
		})
		c.Writer.Flush()
		return
	}

	// Get NodePools with actual node data
	c.SSEvent("progress", gin.H{"message": "Fetching NodePool data...", "progress": 5.0})
	c.Writer.Flush()

	nodePools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		c.SSEvent("error", gin.H{"error": err.Error()})
		c.Writer.Flush()
		return
	}

	if len(nodePools) == 0 {
		c.SSEvent("error", gin.H{"error": "No NodePools found in cluster"})
		c.Writer.Flush()
		return
	}

	// Send progress update after fetching NodePools
	c.SSEvent("progress", gin.H{"message": fmt.Sprintf("Found %d NodePool(s), starting analysis...", len(nodePools)), "progress": 10.0})
	c.Writer.Flush()

	// Create progress callback that maps progress from 10% to 90%
	// This ensures progress never goes backwards and provides better visual feedback
	progressCallback := func(message string, progress float64) {
		// Map progress from 0-100% to 10-90% range
		mappedProgress := 10.0 + (progress * 0.8) // 10% to 90%
		c.SSEvent("progress", gin.H{"message": message, "progress": mappedProgress})
		c.Writer.Flush()
	}

	// Generate recommendations based on actual node capacity with progress updates
	recommendations, err := s.recommender.GenerateRecommendationsFromNodePools(ctx, nodePools, progressCallback)

	if err != nil {
		c.SSEvent("error", gin.H{"error": err.Error()})
		c.Writer.Flush()
		return
	}

	// Send progress update before calculating final costs
	c.SSEvent("progress", gin.H{"message": "Calculating cluster-wide costs...", "progress": 90.0})
	c.Writer.Flush()

	// Calculate cluster-wide costs from recommendations
	// Since recommendations now includes all NodePools, we can sum directly
	var recommendedClusterCost float64
	var recommendedNodes int
	var totalCurrentNodes int
	var totalCurrentCost float64
	costUnknown := false
	for _, rec := range recommendations {
		recommendedClusterCost += rec.RecommendedCost
		recommendedNodes += rec.RecommendedNodes
		totalCurrentCost += rec.CurrentCost
		totalCurrentNodes += rec.CurrentNodes
		if rec.CurrentCostUnknown {
			costUnknown = true
		}
	}

	// Send final progress update
	c.SSEvent("progress", gin.H{"message": "Finalizing recommendations...", "progress": 95.0})
	c.Writer.Flush()

	// Send final result
	c.SSEvent("complete", gin.H{
		"recommendations": recommendations,
		"count":           len(recommendations),
		"totalNodePools":  len(nodePools),
		"clusterCost": gin.H{
			"current":     totalCurrentCost,
			"recommended": recommendedClusterCost,
			"savings":     totalCurrentCost - recommendedClusterCost,
			"costUnknown": costUnknown,
			"currency":    recommender.Currency(s.config),
		},
		"clusterNodes": gin.H{
			"current":     totalCurrentNodes,
			"recommended": recommendedNodes,
		},
		"note": "Recommendations based on actual NodePool capacity and node usage data",
	})
	c.Writer.Flush()
}

// GenerateRecommendations godoc
// @Summary      Generate recommendations
// @Description  Generate NodePool recommendations (alias for GET /recommendations)
// @Tags         recommendations
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Recommendations"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /recommendations [post]
func (s *Server) generateRecommendations(c *gin.Context) {
	// Use NodePool-based recommendations (based on actual node capacity)
	s.getRecommendations(c)
}

// GetWorkloadMetrics godoc
// @Summary      Get workload metrics (deprecated)
// @Description  This endpoint is deprecated. Prometheus support has been removed.
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Success      501  {object}  map[string]interface{}  "Not implemented"
// @Router       /metrics/workload [get]
func (s *Server) getWorkloadMetrics(c *gin.Context) {
	// Prometheus support removed - metrics endpoints are no longer available
	c.JSON(501, gin.H{
		"error": "Prometheus support has been removed. Recommendations now use Kubernetes resource requests and node usage data.",
	})
}

// GetWorkloadsMetrics godoc
// @Summary      Get workloads metrics (deprecated)
// @Description  This endpoint is deprecated. Prometheus support has been removed.
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Success      501  {object}  map[string]interface{}  "Not implemented"
// @Router       /metrics/workloads [post]
func (s *Server) getWorkloadsMetrics(c *gin.Context) {
	// Prometheus support removed - metrics endpoints are no longer available
	c.JSON(501, gin.H{
		"error": "Prometheus support has been removed. Recommendations now use Kubernetes resource requests and node usage data.",
	})
}

// ListNamespaces godoc
// @Summary      List namespaces
// @Description  List all Kubernetes namespaces in the cluster
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "List of namespaces"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /namespaces [get]
func (s *Server) listNamespaces(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{
			"error": "Kubernetes client not configured",
			"hint":  "Set KUBECONFIG environment variable or ensure kubeconfig is accessible",
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	namespaces, err := s.k8sClient.ListNamespaces(ctx)
	if err != nil {
		c.JSON(500, gin.H{
			"error": err.Error(),
			"hint":  "Check that kubeconfig is valid and you have access to the cluster",
		})
		return
	}

	c.JSON(200, gin.H{
		"namespaces": namespaces,
	})
}

// ListWorkloads godoc
// @Summary      List workloads
// @Description  List all workloads (Deployments, StatefulSets, DaemonSets) in a namespace
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Param        namespace  query     string  true  "Namespace name"
// @Success      200       {object}  map[string]interface{}  "List of workloads"
// @Failure      400       {object}  map[string]interface{}  "Bad request - namespace required"
// @Failure      503       {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500       {object}  map[string]interface{}  "Internal server error"
// @Router       /workloads [get]
func (s *Server) listWorkloads(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{
			"error": "Kubernetes client not configured",
			"hint":  "Set KUBECONFIG environment variable or ensure kubeconfig is accessible",
		})
		return
	}

	namespace := c.Query("namespace")
	if namespace == "" {
		c.JSON(400, gin.H{"error": "namespace query parameter is required"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	workloads, err := s.k8sClient.ListWorkloads(ctx, namespace)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			c.JSON(504, gin.H{
				"error": "Request timeout listing workloads",
				"hint":  fmt.Sprintf("Listing workloads in namespace '%s' took longer than 60 seconds. The API server may be under load.", namespace),
			})
			return
		}
		c.JSON(500, gin.H{
			"error": err.Error(),
			"hint":  fmt.Sprintf("Check that namespace '%s' exists and you have permissions to list workloads", namespace),
		})
		return
	}

	c.JSON(200, gin.H{
		"workloads": workloads,
	})
}

// ListAllWorkloads godoc
// @Summary      List all workloads
// @Description  List all workloads (Deployments, StatefulSets, DaemonSets, Jobs) across all namespaces
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Success      200       {object}  map[string]interface{}  "List of workloads"
// @Failure      503       {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500       {object}  map[string]interface{}  "Internal server error"
// @Router       /workloads/all [get]
func (s *Server) listAllWorkloads(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{
			"error": "Kubernetes client not configured",
			"hint":  "Set KUBECONFIG environment variable or ensure kubeconfig is accessible",
		})
		return
	}

	// Use longer timeout for large clusters - listing workloads across all namespaces
	// and fetching all pods can take time
	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	defer cancel()

	workloads, err := s.k8sClient.ListAllWorkloads(ctx)
	if err != nil {
		// Check if it's a timeout error
		if ctx.Err() == context.DeadlineExceeded {
			c.JSON(504, gin.H{
				"error": "Request timeout - cluster may be too large",
				"hint":  "The request took longer than 120 seconds. Consider filtering by namespace or increasing the timeout.",
			})
			return
		}
		c.JSON(500, gin.H{
			"error": err.Error(),
			"hint":  "Check that you have permissions to list workloads across namespaces",
		})
		return
	}

	c.JSON(200, gin.H{
		"workloads": workloads,
		"count":     len(workloads),
	})
}

// GetWorkload godoc
// @Summary      Get workload
// @Description  Get details of a specific workload (Deployment, StatefulSet, or DaemonSet)
// @Tags         workloads
// @Accept       json
// @Produce      json
// @Param        namespace  path      string  true  "Namespace name"
// @Param        name       path      string  true  "Workload name"
// @Param        type       query     string  false  "Workload type (deployment, statefulset, daemonset)" default(deployment)
// @Success      200        {object}  map[string]interface{}  "Workload details"
// @Failure      503        {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500        {object}  map[string]interface{}  "Internal server error"
// @Router       /workloads/{namespace}/{name} [get]
func (s *Server) getWorkload(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	namespace := c.Param("namespace")
	name := c.Param("name")
	workloadType := c.DefaultQuery("type", "deployment")

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	workload, err := s.k8sClient.GetWorkload(ctx, namespace, name, workloadType)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"workload": workload,
	})
}

// ListNodePools godoc
// @Summary      List NodePools
// @Description  List all Karpenter NodePools in the cluster with actual node data
// @Tags         nodepools
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "List of NodePools"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /nodepools [get]
func (s *Server) listNodePools(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if !s.karpenterRequired(c) {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second) // Increased timeout for cost calculations
	defer cancel()

	nodePools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Calculate costs for each NodePool using AWS Pricing API if available
	if s.recommender != nil {
		for i := range nodePools {
			np := &nodePools[i]
			var totalCost float64
			var overallPricingSource = recommender.PricingSourceUnknown
			costUnknown := false

			// Calculate cost based on actual nodes if available
			if len(np.ActualNodes) > 0 {
				for _, node := range np.ActualNodes {
					if node.InstanceType != "" {
						capacityType := node.CapacityType
						if capacityType == "" {
							capacityType = np.CapacityType
						}
						if capacityType == "" {
							capacityType = "on-demand"
						}
						// Normalize capacity type
						if capacityType != "spot" {
							capacityType = "on-demand"
						}
						// Calculate cost for this node using the recommender's EstimateCostWithSource method
						pricingResult, _ := s.recommender.EstimateCostWithSource(ctx, []string{node.InstanceType}, capacityType, 1)
						nodeCost := pricingResult.Cost
						totalCost += nodeCost
						if pricingResult.Source == recommender.PricingSourceUnknown {
							// Unpriceable node: summing it as $0 would understate
							// the pool's cost, so the total is flagged unknown.
							costUnknown = true
						}
						overallPricingSource = recommender.CombinePricingSources(overallPricingSource, pricingResult.Source)
					}
				}
			} else if len(np.InstanceTypes) > 0 && np.CurrentNodes > 0 {
				// Fallback: Use NodePool's instance types and current node count
				capacityType := np.CapacityType
				if capacityType == "" {
					capacityType = "on-demand"
				}
				// Normalize capacity type
				if capacityType != "spot" {
					capacityType = "on-demand"
				}
				// Calculate cost for all nodes in this NodePool
				pricingResult, _ := s.recommender.EstimateCostWithSource(ctx, np.InstanceTypes, capacityType, np.CurrentNodes)
				totalCost = pricingResult.Cost
				overallPricingSource = pricingResult.Source
				costUnknown = pricingResult.Source == recommender.PricingSourceUnknown
			}

			// Update NodePool with calculated cost
			np.CostUnknown = costUnknown
			if totalCost > 0 {
				np.EstimatedCost = totalCost
				np.PricingSource = string(overallPricingSource)
			}
		}
	}

	c.JSON(200, gin.H{
		"nodepools": withWhatIf(nodePools, s.instancePricer(ctx), s.spotMarket),
	})
}

// GetNodePoolRecommendations godoc
// @Summary      Get NodePool recommendations
// @Description  Get cost-optimized NodePool recommendations based on actual node capacity and usage
// @Tags         nodepools
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "NodePool recommendations"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /nodepools/recommendations [get]
func (s *Server) getNodePoolRecommendations(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	// Get NodePools with actual node data
	nodePools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Generate recommendations based on actual node capacity
	recommendations, err := s.recommender.GenerateRecommendationsFromNodePools(ctx, nodePools, nil)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"recommendations": recommendations,
		"count":           len(recommendations),
	})
}

// GetNodePool godoc
// @Summary      Get NodePool
// @Description  Get details of a specific Karpenter NodePool
// @Tags         nodepools
// @Accept       json
// @Produce      json
// @Param        name   path      string  true  "NodePool name"
// @Success      200     {object}  map[string]interface{}  "NodePool details"
// @Failure      503     {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500     {object}  map[string]interface{}  "Internal server error"
// @Router       /nodepools/{name} [get]
func (s *Server) getNodePool(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if !s.karpenterRequired(c) {
		return
	}

	name := c.Param("name")

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	nodePool, err := s.k8sClient.GetNodePool(ctx, name)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"nodepool": nodePool,
	})
}

// GetNodeDisruptions godoc
// @Summary      Get node disruptions
// @Description  Get information about node disruptions and blocked deletions
// @Tags         nodes
// @Accept       json
// @Produce      json
// @Param        hours  query     int  false  "Hours to look back (default: 24, max: 168)" default(24)
// @Success      200    {object}  map[string]interface{}  "Node disruptions"
// @Failure      400    {object}  map[string]interface{}  "Bad request - invalid hours parameter"
// @Failure      503    {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500    {object}  map[string]interface{}  "Internal server error"
// @Router       /disruptions [get]
func (s *Server) getNodeDisruptions(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	// Hours parameter is now only used for historical events (nodes already deleted)
	// Current disruptions are based on live node state
	sinceHours := 24
	if hoursStr := c.Query("hours"); hoursStr != "" {
		if hours, err := strconv.Atoi(hoursStr); err != nil {
			c.JSON(400, gin.H{"error": "invalid hours parameter, must be a positive integer"})
			return
		} else {
			if hours <= 0 {
				sinceHours = 24
			} else if hours > 168 {
				// Cap at 168 hours (7 days) to prevent excessive queries
				sinceHours = 168
			} else {
				sinceHours = hours
			}
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	disruptions, err := s.k8sClient.GetNodeDisruptions(ctx, sinceHours)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	s.enrichDisruptionsWithCost(ctx, disruptions)

	var totalCostPerHour float64
	blockedCount := 0
	activeCount := 0
	byNodePool := map[string]float64{}
	for i := range disruptions {
		d := &disruptions[i]
		if d.IsBlocked {
			blockedCount++
		} else {
			activeCount++
		}
		if d.CostPerHour != nil {
			totalCostPerHour += *d.CostPerHour
			if d.NodePool != "" {
				byNodePool[d.NodePool] += *d.CostPerHour
			}
		}
	}

	summary := gin.H{
		"blockedCount":     blockedCount,
		"activeCount":      activeCount,
		"totalCostPerHour": totalCostPerHour,
		"totalCostPerDay":  totalCostPerHour * 24,
		"byNodePool":       byNodePool,
		"currency":         recommender.Currency(s.config),
	}

	c.JSON(200, gin.H{
		"disruptions": disruptions,
		"summary":     summary,
		"sinceHours":  sinceHours, // Only used for historical deleted nodes
		"count":       len(disruptions),
		"note":        "Disruptions are based on current live node state, not historical events",
	})
}

// enrichDisruptionsWithCost fills CostPerHour/CostSource on disruptions whose
// node still exists and has an instance type. Uses the recommender's cached
// pricing (same source as the cluster summary).
func (s *Server) enrichDisruptionsWithCost(ctx context.Context, disruptions []kubernetes.NodeDisruptionInfo) {
	if s.recommender == nil {
		return
	}
	for i := range disruptions {
		d := &disruptions[i]
		if !d.NodeStillExists || d.InstanceType == "" {
			continue
		}
		capacityType := d.CapacityType
		if capacityType != "spot" {
			capacityType = "on-demand"
		}
		pricingResult, _ := s.recommender.EstimateCostWithSource(ctx, []string{d.InstanceType}, capacityType, 1)
		if pricingResult.Cost > 0 {
			cost := pricingResult.Cost
			d.CostPerHour = &cost
			d.CostSource = string(pricingResult.Source)
		}
	}
}

// GetRecentNodeDeletions godoc
// @Summary      Get recent node deletions
// @Description  Get information about recently deleted nodes
// @Tags         nodes
// @Accept       json
// @Produce      json
// @Param        hours  query     int  false  "Hours to look back (default: 24, max: 168)" default(24)
// @Success      200    {object}  map[string]interface{}  "Recent node deletions"
// @Failure      400    {object}  map[string]interface{}  "Bad request - invalid hours parameter"
// @Failure      503    {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500    {object}  map[string]interface{}  "Internal server error"
// @Router       /disruptions/recent [get]
func (s *Server) getRecentNodeDeletions(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	// Get hours parameter (default to 24 hours)
	sinceHours := 24
	if hoursStr := c.Query("hours"); hoursStr != "" {
		if hours, err := strconv.Atoi(hoursStr); err != nil {
			c.JSON(400, gin.H{"error": "invalid hours parameter, must be a positive integer"})
			return
		} else {
			if hours <= 0 {
				sinceHours = 24
			} else if hours > 168 {
				// Cap at 168 hours (7 days) to prevent excessive queries
				sinceHours = 168
			} else {
				sinceHours = hours
			}
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	deletions, err := s.k8sClient.GetRecentNodeDeletions(ctx, sinceHours)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"deletions":  deletions,
		"sinceHours": sinceHours,
		"count":      len(deletions),
	})
}

// GetNodesWithUsage godoc
// @Summary      Get nodes with usage
// @Description  Get all nodes with CPU and memory usage data calculated from pod resource requests
// @Tags         nodes
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Nodes with usage data"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /nodes [get]
func (s *Server) getNodesWithUsage(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	// Increase timeout to 60 seconds to handle many nodes with retries
	// Each node can take time with retries, so we need more time for clusters with many nodes
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	nodes, err := s.k8sClient.GetAllNodesWithUsage(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	c.JSON(200, gin.H{
		"nodes": nodes,
		"count": len(nodes),
	})
}

// TopologyPodResources is per-pod request totals for topology visualization.
type TopologyPodResources struct {
	CPUCores  float64 `json:"cpuCores"`
	MemoryGiB float64 `json:"memoryGiB"`
	GPU       float64 `json:"gpu"`
	// GPUMemMiB is the pod's GPU memory claim in MiB (explicit gpumem request,
	// whole-GPU estimate, or hami annotation actuals). 0 when unknown.
	GPUMemMiB float64 `json:"gpuMemMiB"`
}

// TopologyPod is a pod scheduled on a node with parsed request sizes.
type TopologyPod struct {
	Name         string               `json:"name"`
	Namespace    string               `json:"namespace"`
	NodeName     string               `json:"nodeName"`
	WorkloadName string               `json:"workloadName,omitempty"`
	WorkloadType string               `json:"workloadType,omitempty"`
	QOSClass     string               `json:"qosClass,omitempty"`
	Requests     TopologyPodResources `json:"requests"`
	// GPUDevices carries the HAMi placement (which physical GPU index, UUID,
	// memory) when the pod has a hami.io/vgpu-devices-allocated annotation.
	GPUDevices []kubernetes.GPUDevice `json:"gpuDevices,omitempty"`
	// Usage is what the pod actually uses (Prometheus p95 over 24h, else
	// live metrics-server), when a usage source is available. Display only.
	Usage *usage.PodUsage `json:"usage,omitempty"`
	// CostPerMonth is the pod's part of the price of its node, as on the
	// Costs page. nil without a price, and without a GPU on a GPU node.
	CostPerMonth *float64 `json:"costPerMonth,omitempty"`
	HostNetwork  bool     `json:"-"` // on the network of its node
}

// TopologyNode is a node with its pods for the topology view.
type TopologyNode struct {
	Name               string                `json:"name"`
	NodePool           string                `json:"nodePool"`
	NodeGroup          string                `json:"nodeGroup,omitempty"` // the provider's, for nodes without a NodePool
	InstanceType       string                `json:"instanceType"`
	CapacityType       string                `json:"capacityType"`
	Architecture       string                `json:"architecture"`
	Zone               string                `json:"zone,omitempty"`
	CPUUsage           *kubernetes.NodeUsage `json:"cpuUsage,omitempty"`
	MemoryUsage        *kubernetes.NodeUsage `json:"memoryUsage,omitempty"`
	PodCount           int                   `json:"podCount"`
	Pods               []TopologyPod         `json:"pods"`
	CreationTime       string                `json:"creationTime,omitempty"`
	GPUCapacity        float64               `json:"gpuCapacity,omitempty"`
	GPUAllocated       float64               `json:"gpuAllocated,omitempty"`
	GPUModel           string                `json:"gpuModel,omitempty"`
	GPUMemTotalMiB     float64               `json:"gpuMemTotalMiB,omitempty"`
	GPUMemAllocatedMiB float64               `json:"gpuMemAllocatedMiB,omitempty"`
	GPUPods            int                   `json:"gpuPods,omitempty"`
	// GPUBusyPercent is how much of the last 24 hours its GPUs were working.
	// Of the node, not of a pod: pods can share a card. nil when not measured.
	GPUBusyPercent *float64 `json:"gpuBusyPercent,omitempty"`
	HamiDetected   bool     `json:"hamiDetected,omitempty"`
	// NotReady is set when the node's Ready condition is not True.
	NotReady *kubernetes.NodeNotReady `json:"notReady,omitempty"`
	// LeavingSince is when the node was marked for deletion; it takes no new
	// pods but runs, and costs, until it is gone.
	LeavingSince string `json:"leavingSince,omitempty"`
	// CostPerHour is the node's hourly price (Spot at the market price when
	// a Spot market is configured); nil when it cannot be priced. Feeds
	// the Topology Cost lens.
	CostPerHour *float64 `json:"costPerHour"`
	CostSource  string   `json:"costSource,omitempty"` // recommender.PricingSource
	PricedAs    string   `json:"pricedAs,omitempty"`   // capacity type the price assumes
	// OtherCapacity is the price of the same node the other way: on-demand for
	// a Spot node, Spot for an on-demand one.
	OtherCapacity *OtherCapacity `json:"otherCapacity,omitempty"`
	// Interruption is how often AWS takes this instance type back. Spot nodes
	// only, and only with a Spot market configured.
	Interruption *NodeInterruption `json:"interruption,omitempty"`
	// Where pods can go, for the fit check.
	PodsUnknown   bool               `json:"-"`
	Unschedulable bool               `json:"-"`
	Taints        []kubernetes.Taint `json:"-"`
}

func (s *Server) topologyRequestsFromPod(p kubernetes.PodInfo) TopologyPodResources {
	var out TopologyPodResources
	out.GPU = p.GPURequested
	// Prefer actual placement from the hami annotation over the request.
	if mem := p.GPUDeviceMemoryMiB(); mem > 0 {
		out.GPUMemMiB = mem
	} else {
		out.GPUMemMiB = p.GPUMemRequestMiB
	}
	if p.Requests.CPU != "" {
		if q, err := resource.ParseQuantity(p.Requests.CPU); err == nil {
			out.CPUCores = float64(q.MilliValue()) / 1000.0
		} else {
			debugLog(
				s.config.Debug,
				"[topology] failed to parse CPU request for pod %s/%s (%q): %v\n",
				p.Namespace,
				p.Name,
				p.Requests.CPU,
				err,
			)
		}
	}
	if p.Requests.Memory != "" {
		if q, err := resource.ParseQuantity(p.Requests.Memory); err == nil {
			out.MemoryGiB = float64(q.Value()) / (1024 * 1024 * 1024)
		} else {
			debugLog(
				s.config.Debug,
				"[topology] failed to parse memory request for pod %s/%s (%q): %v\n",
				p.Namespace,
				p.Name,
				p.Requests.Memory,
				err,
			)
		}
	}
	return out
}

// buildTopologyNodes lists nodes and the pods on them (one paginated pod
// list) and returns them in the topology shape, at most maxPodsPerNode pods
// per node (largest CPU request first). Cost and usage are attached by the
// caller. Shared by GET /topology and the placement-history sampler.
func (s *Server) buildTopologyNodes(ctx context.Context, maxPodsPerNode int) ([]TopologyNode, error) {
	nodes, err := s.k8sClient.GetAllNodesWithUsage(ctx)
	if err != nil {
		debugLog(s.config.Debug, "[topology] failed to fetch nodes: %v\n", err)
		return nil, err
	}
	debugLog(s.config.Debug, "[topology] fetched %d nodes\n", len(nodes))

	nodeNames := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		nodeNames[n.Name] = true
	}

	allPods, err := s.k8sClient.GetPodsOnNodes(ctx, nodeNames)
	if err != nil {
		debugLog(s.config.Debug, "[topology] failed to fetch pods on nodes: %v\n", err)
		return nil, err
	}
	debugLog(s.config.Debug, "[topology] fetched %d pods across selected nodes\n", len(allPods))

	podsByNode := make(map[string][]kubernetes.PodInfo)
	var terminalSkipped int
	for _, p := range allPods {
		if p.Phase == "Succeeded" || p.Phase == "Failed" {
			terminalSkipped++
			continue
		}
		podsByNode[p.NodeName] = append(podsByNode[p.NodeName], p)
	}
	debugLog(
		s.config.Debug,
		"[topology] grouped pods by node: nodesWithPods=%d terminalPodsSkipped=%d\n",
		len(podsByNode),
		terminalSkipped,
	)

	out := make([]TopologyNode, 0, len(nodes))
	for _, node := range nodes {
		type podWithReq struct {
			pod kubernetes.PodInfo
			req TopologyPodResources
		}

		list := make([]podWithReq, 0, len(podsByNode[node.Name]))
		for _, p := range podsByNode[node.Name] {
			list = append(list, podWithReq{
				pod: p,
				req: s.topologyRequestsFromPod(p),
			})
		}

		sort.Slice(list, func(i, j int) bool {
			return list[i].req.CPUCores > list[j].req.CPUCores
		})
		originalLen := len(list)
		if len(list) > maxPodsPerNode {
			list = list[:maxPodsPerNode]
			debugLog(
				s.config.Debug,
				"[topology] truncated pods for node=%s from %d to %d by maxPodsPerNode\n",
				node.Name,
				originalLen,
				len(list),
			)
		}

		topPods := make([]TopologyPod, 0, len(list))
		for _, entry := range list {
			topPods = append(topPods, TopologyPod{
				Name:         entry.pod.Name,
				Namespace:    entry.pod.Namespace,
				NodeName:     entry.pod.NodeName,
				WorkloadName: entry.pod.WorkloadName,
				WorkloadType: entry.pod.WorkloadType,
				QOSClass:     entry.pod.QOSClass,
				Requests:     entry.req,
				GPUDevices:   entry.pod.GPUDevices,
				HostNetwork:  entry.pod.HostNetwork,
			})
		}

		out = append(out, TopologyNode{
			Name:               node.Name,
			NodePool:           node.NodePool,
			NodeGroup:          node.NodeGroup,
			InstanceType:       node.InstanceType,
			CapacityType:       node.CapacityType,
			Architecture:       node.Architecture,
			Zone:               node.Zone,
			CPUUsage:           node.CPUUsage,
			MemoryUsage:        node.MemoryUsage,
			PodCount:           node.PodCount,
			Pods:               topPods,
			CreationTime:       node.CreationTime,
			GPUCapacity:        node.GPUCapacity,
			GPUAllocated:       node.GPUAllocated,
			GPUModel:           node.GPUModel,
			GPUMemTotalMiB:     node.GPUMemTotalMiB,
			GPUMemAllocatedMiB: node.GPUMemAllocatedMiB,
			GPUPods:            node.GPUPods,
			HamiDetected:       node.HamiDetected,
			NotReady:           node.NotReady,
			LeavingSince:       node.LeavingSince,
			PodsUnknown:        node.PodsUnknown,
			Unschedulable:      node.Unschedulable,
			Taints:             node.Taints,
		})
	}
	return out, nil
}

// GetTopology godoc
// @Summary      Get cluster topology (nodes and pods)
// @Description  Nodes with scheduled pods and per-pod resource requests for topology visualization
// @Tags         nodes
// @Accept       json
// @Produce      json
// @Param        maxPodsPerNode  query     int  false  "Max pods per node (default 200, max 1000)"
// @Success      200  {object}  map[string]interface{}  "Topology data"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /topology [get]
func (s *Server) getTopology(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	maxPodsPerNode := 200
	if v := c.Query("maxPodsPerNode"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxPodsPerNode = n
			if maxPodsPerNode > 1000 {
				maxPodsPerNode = 1000
			}
		} else {
			debugLog(
				s.config.Debug,
				"[topology] invalid maxPodsPerNode query value %q, using default %d\n",
				v,
				maxPodsPerNode,
			)
		}
	}
	debugLog(
		s.config.Debug,
		"[topology] request received remote=%s maxPodsPerNode=%d\n",
		c.ClientIP(),
		maxPodsPerNode,
	)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	defer cancel()

	out, err := s.buildTopologyNodes(ctx, maxPodsPerNode)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	if price := s.instancePricer(ctx); price != nil {
		attachTopologyCost(out, price)
		// Looked up beyond this request: what is late is there for the next one.
		other := otherCapacityPrices(out, s.instancePricer(context.WithoutCancel(ctx)), otherCapacityWait)
		attachOtherCapacity(out, other, s.spotMarket)
	}
	spot := s.attachTopologyInterruption(out)
	usageCtx, cancelUsage := context.WithTimeout(ctx, usageWait)
	snap := s.usage.Get(usageCtx)
	cancelUsage()
	attachTopologyUsage(out, snap)
	attachPodCost(out)
	debugLog(s.config.Debug, "[topology] returning topology response with %d nodes\n", len(out))

	c.JSON(200, gin.H{
		"currency":   recommender.Currency(s.config),
		"nodes":      out,
		"count":      len(out),
		"usage":      snap,
		"gpuUsage":   gpuUsageOf(snap),
		"spotMarket": spot,
		// Without a reading: whether one is on its way.
		"usageLoading": snap == nil && s.usage.Running(),
	})
}

// GetClusterSummary godoc
// @Summary      Get cluster summary
// @Description  Get cluster-wide statistics including node counts, CPU/memory usage, and capacity type distribution
// @Tags         cluster
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Cluster summary"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /cluster/summary [get]
func (s *Server) getClusterSummary(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	nodes, err := s.k8sClient.GetAllNodesWithUsage(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Aggregate cluster-wide statistics
	var totalNodes, spotNodes, onDemandNodes, totalPods int
	var totalCPUUsed, totalCPUAllocatable, totalMemoryUsed, totalMemoryAllocatable float64
	var totalGPUCapacity, totalGPUAllocated float64
	var totalGPUMem, totalGPUMemAllocated float64
	var totalGPUPods int
	gpuHamiDetected := false
	gpuByModel := make(map[string]struct {
		total, allocated, memTotal, memAllocated float64
		pods                                     int
	})
	nodesWithInstanceType := 0

	for _, node := range nodes {
		totalNodes++

		if node.InstanceType != "" {
			nodesWithInstanceType++
		}

		// Count by capacity type
		switch node.CapacityType {
		case "spot":
			spotNodes++
		case "on-demand", "":
			onDemandNodes++
		default:
			onDemandNodes++ // Default to on-demand for unknown types
		}

		// Sum pod counts
		totalPods += node.PodCount
		totalGPUPods += node.GPUPods
		if node.HamiDetected {
			gpuHamiDetected = true
		}

		// Sum CPU usage and allocatable
		if node.CPUUsage != nil {
			totalCPUUsed += node.CPUUsage.Used
			totalCPUAllocatable += node.CPUUsage.Allocatable
		}

		// Sum Memory usage and allocatable
		if node.MemoryUsage != nil {
			totalMemoryUsed += node.MemoryUsage.Used
			totalMemoryAllocatable += node.MemoryUsage.Allocatable
		}

		// Sum GPU capacity and allocation
		if node.GPUCapacity > 0 || node.GPUAllocated > 0 {
			totalGPUCapacity += node.GPUCapacity
			totalGPUAllocated += node.GPUAllocated
			totalGPUMem += node.GPUMemTotalMiB
			totalGPUMemAllocated += node.GPUMemAllocatedMiB
			model := node.GPUModel
			if model == "" {
				model = "unknown"
			}
			m := gpuByModel[model]
			m.total += node.GPUCapacity
			m.allocated += node.GPUAllocated
			m.memTotal += node.GPUMemTotalMiB
			m.memAllocated += node.GPUMemAllocatedMiB
			m.pods += node.GPUPods
			gpuByModel[model] = m
		}
	}

	// Calculate percentages
	var cpuPercent, memoryPercent float64
	if totalCPUAllocatable > 0 {
		cpuPercent = (totalCPUUsed / totalCPUAllocatable) * 100
		if cpuPercent > 100 {
			cpuPercent = 100
		}
	}
	if totalMemoryAllocatable > 0 {
		memoryPercent = (totalMemoryUsed / totalMemoryAllocatable) * 100
		if memoryPercent > 100 {
			memoryPercent = 100
		}
	}

	// Calculate cluster cost using AWS Pricing API if available
	var totalClusterCost float64
	var overallPricingSource = recommender.PricingSourceUnknown
	costUnknown := false
	if s.recommender != nil {
		debugLog(s.config.Debug, "Calculating cluster cost for %d nodes...\n", totalNodes)
		for _, node := range nodes {
			if node.InstanceType != "" {
				capacityType := node.CapacityType
				if capacityType == "" {
					capacityType = "on-demand"
				}
				// Normalize capacity type
				if capacityType != "spot" {
					capacityType = "on-demand"
				}
				// Calculate cost for this node using the recommender's EstimateCost method
				pricingResult, _ := s.recommender.EstimateCostWithSource(ctx, []string{node.InstanceType}, capacityType, 1)
				nodeCost := pricingResult.Cost
				totalClusterCost += nodeCost
				if pricingResult.Source == recommender.PricingSourceUnknown {
					// Unpriceable node: summing it as $0 would understate the
					// cluster cost (and fake savings), so flag the total.
					costUnknown = true
				}
				debugLog(s.config.Debug, "Node %s (%s): %.4f/hr (source: %s)\n", node.Name, node.InstanceType, nodeCost, pricingResult.Source)
				overallPricingSource = recommender.CombinePricingSources(overallPricingSource, pricingResult.Source)
			}
		}
		debugLog(s.config.Debug, "Total cluster cost: %.4f/hr (source: %s)\n", totalClusterCost, overallPricingSource)
	}

	summaryData := gin.H{
		"totalNodes":        totalNodes,
		"spotNodes":         spotNodes,
		"onDemandNodes":     onDemandNodes,
		"totalPods":         totalPods,
		"cpuUsed":           totalCPUUsed,
		"cpuAllocatable":    totalCPUAllocatable,
		"cpuPercent":        cpuPercent,
		"memoryUsed":        totalMemoryUsed,
		"memoryAllocatable": totalMemoryAllocatable,
		"memoryPercent":     memoryPercent,
	}

	if notReady := notReadyNodes(nodes, time.Now()); len(notReady) > 0 {
		summaryData["notReadyNodes"] = notReady
	}

	// Add cost information if available
	if totalClusterCost > 0 {
		summaryData["estimatedCost"] = totalClusterCost
		summaryData["costPerHour"] = totalClusterCost
		summaryData["pricingSource"] = overallPricingSource
	}

	// When no node has instance-type metadata, costs cannot be calculated
	// (on-prem nodes). Signal this to the frontend so it shows "n/a" instead of $0.00.
	if totalNodes > 0 && nodesWithInstanceType == 0 {
		summaryData["costUnknown"] = true
	} else if costUnknown {
		// At least one node's price is unavailable: the total is a partial sum
		// (unpriced nodes counted as $0) and would understate cost. Mark it so
		// consumers don't treat the number as the true cluster cost.
		summaryData["costUnknown"] = true
	}

	// Add GPU totals if any node reports GPU capacity
	if totalGPUCapacity > 0 || totalGPUAllocated > 0 {
		byModel := make([]gin.H, 0, len(gpuByModel))
		for model, m := range gpuByModel {
			byModel = append(byModel, gin.H{
				"model":              model,
				"total":              m.total,
				"allocated":          m.allocated,
				"memoryTotalMiB":     m.memTotal,
				"memoryAllocatedMiB": m.memAllocated,
				"pods":               m.pods,
			})
		}
		summaryData["gpu"] = gin.H{
			"total":              totalGPUCapacity,
			"allocated":          totalGPUAllocated,
			"free":               totalGPUCapacity - totalGPUAllocated,
			"memoryTotalMiB":     totalGPUMem,
			"memoryAllocatedMiB": totalGPUMemAllocated,
			"hamiDetected":       gpuHamiDetected,
			"podsWithGPU":        totalGPUPods,
			"byModel":            byModel,
		}
	}

	c.JSON(200, gin.H{
		"summary": summaryData,
	})
}

// notReadyGrace leaves out nodes that are still joining: every new node is
// NotReady for its first moments.
const notReadyGrace = 2 * time.Minute

// NotReadyNode is one node the Overview warns about.
type NotReadyNode struct {
	Name     string `json:"name"`
	NodePool string `json:"nodePool,omitempty"`
	kubernetes.NodeNotReady
}

// notReadyNodes lists the nodes that have not been Ready for longer than
// notReadyGrace, the longest first.
func notReadyNodes(nodes []kubernetes.NodeInfo, now time.Time) []NotReadyNode {
	var out []NotReadyNode
	for _, n := range nodes {
		// A node on its way out stops answering as part of leaving.
		if n.NotReady == nil || n.LeavingSince != "" {
			continue
		}
		if since, err := time.Parse(time.RFC3339, n.NotReady.Since); err == nil && now.Sub(since) < notReadyGrace {
			continue
		}
		out = append(out, NotReadyNode{Name: n.Name, NodePool: n.NodePool, NodeNotReady: *n.NotReady})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since < out[j].Since })
	return out
}

// GetRecommendationsFromClusterSummary godoc
// @Summary      Get cluster recommendations with AI explanations
// @Description  Get NodePool recommendations enhanced with AI-generated explanations about changes and benefits
// @Tags         recommendations
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Recommendations with AI explanations"
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /recommendations/cluster-summary [get]
func (s *Server) getRecommendationsFromClusterSummary(c *gin.Context) {
	// Get recommendations from nodepools endpoint first
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if !s.karpenterRequired(c) {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	defer cancel()

	// Get NodePools with actual node data
	nodePools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Generate recommendations based on actual node capacity
	recommendations, err := s.recommender.GenerateRecommendationsFromNodePools(ctx, nodePools, nil)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	// Enhance recommendations with AI explanations if available
	enhancedRecommendations, err := s.recommender.EnhanceRecommendationsWithLLM(ctx, recommendations)
	if err == nil {
		recommendations = enhancedRecommendations
	}

	// Calculate cluster-wide costs from recommendations
	var recommendedClusterCost float64
	for _, rec := range recommendations {
		recommendedClusterCost += rec.RecommendedCost
	}

	// Calculate total current cost from ALL NodePools (including those without recommendations)
	// Use CurrentCost from recommendations for NodePools with recommendations
	var totalCurrentNodes int
	var totalCurrentCost float64
	costUnknown := false
	recommendedNodePoolNames := make(map[string]bool)
	for _, rec := range recommendations {
		recommendedNodePoolNames[rec.NodePoolName] = true
		totalCurrentCost += rec.CurrentCost   // Add current cost from recommendations
		totalCurrentNodes += rec.CurrentNodes // Add current nodes from recommendations
	}

	// For NodePools without recommendations, calculate their cost
	for _, np := range nodePools {
		if !recommendedNodePoolNames[np.Name] && len(np.ActualNodes) > 0 {
			// This NodePool doesn't have a recommendation, add its current cost
			totalCurrentNodes += np.CurrentNodes
			for _, node := range np.ActualNodes {
				if node.InstanceType != "" {
					nodeCapacityType := node.CapacityType
					if nodeCapacityType == "" {
						nodeCapacityType = np.CapacityType
					}
					if nodeCapacityType == "" {
						nodeCapacityType = "on-demand"
					}
					// Normalize capacity type
					if nodeCapacityType == "on-demand" || nodeCapacityType == "onDemand" || nodeCapacityType == "ondemand" {
						nodeCapacityType = "on-demand"
					} else if nodeCapacityType != "spot" {
						nodeCapacityType = "on-demand"
					}
					// Calculate cost using the exported EstimateCostWithSource method
					pricingResult, _ := s.recommender.EstimateCostWithSource(ctx, []string{node.InstanceType}, nodeCapacityType, 1)
					totalCurrentCost += pricingResult.Cost
					if pricingResult.Source == recommender.PricingSourceUnknown {
						// Unpriced node counted as $0 understates the total.
						costUnknown = true
					}
				}
			}
		}
	}

	c.JSON(200, gin.H{
		"recommendations": recommendations,
		"count":           len(recommendations),
		"totalNodePools":  len(nodePools),
		"clusterCost": gin.H{
			"current":     totalCurrentCost,
			"recommended": recommendedClusterCost,
			"savings":     totalCurrentCost - recommendedClusterCost,
			"costUnknown": costUnknown,
		},
		"clusterNodes": gin.H{
			"current": totalCurrentNodes,
			"recommended": func() int {
				sum := 0
				for _, rec := range recommendations {
					sum += rec.RecommendedNodes
				}
				return sum
			}(),
		},
		"note": "Recommendations enhanced with AI explanations about changes and benefits",
	})
}

// WorkloadRequest represents a workload analysis request
// @Description Workload specification for analysis
type WorkloadRequest struct {
	Name          string            `json:"name" example:"web-app"`                           // Workload name
	Namespace     string            `json:"namespace" example:"default"`                      // Kubernetes namespace
	CPU           string            `json:"cpu,omitempty" example:"500m"`                     // CPU limit (optional)
	Memory        string            `json:"memory,omitempty" example:"512Mi"`                 // Memory limit (optional)
	CPURequest    string            `json:"cpuRequest,omitempty" example:"250m"`              // CPU request (optional)
	MemoryRequest string            `json:"memoryRequest,omitempty" example:"256Mi"`          // Memory request (optional)
	GPU           int               `json:"gpu" example:"0"`                                  // Number of GPUs required
	Labels        map[string]string `json:"labels,omitempty" example:"app:web,tier:frontend"` // Workload labels
}

// analyzeKarpenterLog handles POST /api/v1/karpenter/logs/analyze
// @Summary Analyze Karpenter error log
// @Description Analyzes a Karpenter error log and provides explanations and recommendations
// @Tags karpenter
// @Accept json
// @Produce json
// @Param log body LogAnalysisRequest true "Karpenter error log (JSON string)"
// @Success 200 {object} LogAnalysisResponse
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /karpenter/logs/analyze [post]
func (s *Server) analyzeKarpenterLog(c *gin.Context) {
	var req LogAnalysisRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": fmt.Sprintf("Invalid request: %v", err)})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	analysis, err := s.analyzeKarpenterLogInternal(ctx, req.Log)
	if err != nil {
		c.JSON(500, gin.H{"error": fmt.Sprintf("Failed to analyze log: %v", err)})
		return
	}

	c.JSON(200, analysis)
}

// getKarpenterPods handles GET /api/v1/karpenter/pods
// @Summary Get Karpenter pods
// @Description Lists all Karpenter pods in the cluster
// @Tags karpenter
// @Produce json
// @Success 200 {object} map[string]interface{}
// @Failure 500 {object} map[string]string
// @Router /karpenter/pods [get]
func (s *Server) getKarpenterPods(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(500, gin.H{"error": "Kubernetes client not available"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	pods, err := s.k8sClient.FindKarpenterPods(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": fmt.Sprintf("Failed to find Karpenter pods: %v", err)})
		return
	}

	c.JSON(200, gin.H{
		"pods":  pods,
		"count": len(pods),
	})
}

// getKarpenterLogs handles GET /api/v1/karpenter/logs
// @Summary Get Karpenter logs
// @Description Gets logs from a Karpenter pod, optionally filtered for ERROR level
// @Tags karpenter
// @Produce json
// @Param namespace query string true "Pod namespace"
// @Param pod query string true "Pod name"
// @Param errorOnly query bool false "Filter for ERROR level logs only" default(false)
// @Param tailLines query int false "Number of lines to tail" default(100)
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /karpenter/logs [get]
func (s *Server) getKarpenterLogs(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(500, gin.H{"error": "Kubernetes client not available"})
		return
	}

	namespace := c.Query("namespace")
	podName := c.Query("pod")
	if namespace == "" || podName == "" {
		c.JSON(400, gin.H{"error": "namespace and pod query parameters are required"})
		return
	}

	errorOnly := c.Query("errorOnly") == "true"

	var tailLines *int64
	if tailStr := c.Query("tailLines"); tailStr != "" {
		if tail, err := strconv.ParseInt(tailStr, 10, 64); err == nil {
			tailLines = &tail
		}
	} else {
		// Default to 100 lines
		defaultTail := int64(100)
		tailLines = &defaultTail
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	logs, err := s.k8sClient.GetKarpenterLogs(ctx, namespace, podName, errorOnly, tailLines)
	if err != nil {
		// The pod exists but isn't a Karpenter pod: a policy refusal, not a
		// server fault.
		if errors.Is(err, kubernetes.ErrNotKarpenterPod) {
			c.JSON(http.StatusForbidden, gin.H{"error": "pod is not a Karpenter pod"})
			return
		}
		c.JSON(500, gin.H{"error": fmt.Sprintf("Failed to get Karpenter logs: %v", err)})
		return
	}

	c.JSON(200, gin.H{
		"logs":      logs,
		"count":     len(logs),
		"pod":       podName,
		"namespace": namespace,
		"errorOnly": errorOnly,
	})
}
