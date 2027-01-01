package config

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	KubeconfigPath string
	KubeContext    string
	APIPort        string
	// LLM Configuration (supports Ollama, LiteLLM or AWS Bedrock)
	LLMProvider  string // "ollama", "litellm" or "bedrock"
	LLMURL       string
	LLMModel     string
	LLMAPIKey    string
	LLMAWSRegion string // AWS region override for the Bedrock provider (optional)
	LLMMaxTokens int    // Response token cap for the Bedrock provider (0 = model default)
	// LiteLLM gateway metrics auth: Bearer key for the proxy's /metrics
	// endpoint (required by LiteLLM >= v1.85.0). Empty = unauthenticated.
	LiteLLMMetricsAPIKey string
	// LiteLLM gateway cost history: Postgres DSN (e.g. a CNPG cluster) that
	// durably stores per-day spend/token totals. Empty = in-memory store that
	// resets on process restart. If empty, it is composed from
	// GATEWAY_HISTORY_DB_{HOST,PORT,USER,DATABASE} + GATEWAY_HISTORY_DB_PASSWORD.
	GatewayHistoryDSN string
	// Durable serving history: Postgres DSN for raw per-pod serving samples
	// (7d retention by default). Empty = in-memory only (windows capped at
	// HISTORY_WINDOW_HOURS). SERVING_HISTORY_DSN wins; otherwise the gateway
	// DSN is reused so both histories share one CNPG instance.
	ServingHistoryDSN string
	// Durable placement history (Topology time travel): Postgres DSN for the
	// placement keyframes and deltas, read back on startup. Empty = in
	// memory only. PLACEMENT_HISTORY_DSN wins; otherwise the serving (and so
	// gateway) DSN is reused, one CNPG instance for every history.
	PlacementHistoryDSN string
	// Environmental footprint as the cloud provider reports it (carbon and
	// water per day and product). Off unless a provider is configured; this
	// project estimates none of it. FootprintDSN is the Postgres DSN that
	// keeps the history: FOOTPRINT_DSN wins, otherwise the gateway DSN is
	// reused; empty keeps it in memory and re-reads the provider on start.
	FootprintDSN string
	// CostHistoryDSN is the Postgres DSN that keeps the cost per day:
	// COST_HISTORY_DSN, else the gateway history DSN. "" keeps it in memory.
	CostHistoryDSN string
	// CostHistoryRetention (4d, 2w, 1y) and CostHistoryRetentionSize (500MB,
	// 50GB) are how long it is kept, whichever is first. "" is 400 days and no
	// limit of size.
	CostHistoryRetention string
	// CostHistoryFill fills the days before a new history from Prometheus.
	CostHistoryFill          bool
	CostHistoryRetentionSize string
	// Scaleway Environmental Footprint API: a secret key with the
	// EnvironmentalImpactReadOnly permission set, the organization it
	// belongs to and, optionally, the projects to keep (comma-separated in
	// FOOTPRINT_SCALEWAY_PROJECT_IDS; empty = every project).
	FootprintScalewaySecretKey      string
	FootprintScalewayOrganizationID string
	FootprintScalewayProjectIDs     []string
	FootprintRetentionDays          int // default 400
	FootprintBackfillDays           int // default 90
	// SpotMarketURL is a server with canispot.ai's API, for current Spot
	// prices and interruption rates. Empty = off: nothing is sent outside and
	// Spot prices are estimated from the on-demand price.
	SpotMarketURL string
	// Estimated footprint of the AWS nodes, this project's own and separate
	// from the reported one. On when a BoaviztAPI server
	// (FOOTPRINT_ESTIMATE_BOAVIZTA_URL) and PROMETHEUS_URL are set.
	FootprintEstimateBoaviztaURL   string
	FootprintEstimateGridURL       string  // default: the public Energy-Charts API
	FootprintEstimateLifetimeYears float64 // default 6
	// PrometheusURL, when set, is read for p95 pod usage over
	// 24h and DCGM GPU memory; metrics-server is tried otherwise. Never used
	// for recommendations.
	PrometheusURL string
	// PrometheusTenant, when set, is sent as X-Scope-OrgID with every query
	// to PrometheusURL, for multi-tenant APIs such as Grafana Mimir.
	PrometheusTenant string
	// LiteLLMConfigMap* name the ConfigMap holding the LiteLLM proxy's
	// config.yaml, read (routing only: model groups, aliases, fallbacks) for
	// the Gateway page's fallback map. Empty name or namespace = off.
	LiteLLMConfigMapNamespace string
	LiteLLMConfigMapName      string
	LiteLLMConfigMapKey       string
	// Legacy Ollama configuration (for backward compatibility)
	OllamaURL   string
	OllamaModel string
	// PricingProvider is whose price list node costs come from: "aws" or
	// "scaleway". ScalewayZone and AWSRegion are where to read prices of. What
	// is not set is empty until SettlePrices reads it from the nodes.
	PricingProvider string
	ScalewayZone    string
	// PricesFrom says where that came from, and PricesWarning that it does not
	// match where the nodes run. Set by SettlePrices.
	PricesFrom    string
	PricesWarning string
	// AWS Configuration for Pricing API
	AWSRegion          string // AWS region, see PricingProvider
	AWSAccessKeyID     string // AWS access key ID (optional, can use IAM role)
	AWSSecretAccessKey string // AWS secret access key (optional, can use IAM role)
	AWSSessionToken    string // AWS session token (for temporary credentials)
	AgentHistoryFile   string // Where the cost-optimization agent persists its learning history
	Debug              bool
	// APIAuthToken is the shared bearer token for /api/v1 (and /metrics when
	// enabled). Empty = API left open (legacy behavior, logged as a warning);
	// /health stays open either way for probes.
	APIAuthToken string
	// MCPAuthToken turns on the MCP server at /mcp and is the bearer token it
	// asks for. It is not APIAuthToken because the UI hands that one to every
	// browser that opens it.
	MCPAuthToken string
	// PublicURL is the address people open this app at, for links in MCP
	// answers. Empty = links are paths.
	PublicURL string
}

func Load() *Config {
	// Check for new LLM configuration first
	llmProvider := getEnv("LLM_PROVIDER", "")
	llmURL := getEnv("LLM_URL", "")
	llmModel := getEnv("LLM_MODEL", "")
	llmAPIKey := getEnv("LLM_API_KEY", "")

	// Fallback to legacy Ollama configuration if new LLM config not set
	ollamaURL := getEnv("OLLAMA_URL", "")
	ollamaModel := getEnv("OLLAMA_MODEL", "")

	// If new LLM config is provided, use it; otherwise use legacy Ollama config
	if llmURL == "" && ollamaURL != "" {
		llmURL = ollamaURL
		llmModel = ollamaModel
	}

	// Auto-detect provider from URL if not explicitly set
	if llmURL != "" && llmProvider == "" {
		llmURLLower := strings.ToLower(llmURL)
		if strings.Contains(llmURLLower, "/v1/chat/completions") ||
			strings.Contains(llmURLLower, "litellm") ||
			strings.Contains(llmURLLower, "openai") ||
			strings.Contains(llmURLLower, "vllm") {
			llmProvider = "litellm"
		} else {
			llmProvider = "ollama"
		}
	}

	// Set defaults if still empty
	if llmURL == "" {
		llmURL = "http://localhost:11434"
	}
	// No sensible default model exists for Bedrock (model access is
	// account-specific), so leave it empty and let the client report it.
	if llmModel == "" && llmProvider != "bedrock" {
		llmModel = "granite4:latest"
	}
	if llmProvider == "" {
		llmProvider = "ollama"
	}

	// Set legacy Ollama fields for backward compatibility
	// If legacy env vars were provided, use them; otherwise use the LLM defaults
	if ollamaURL == "" {
		ollamaURL = llmURL
	}
	if ollamaModel == "" {
		ollamaModel = llmModel
	}

	return &Config{
		KubeconfigPath:           getEnv("KUBECONFIG", ""),
		KubeContext:              getEnv("KUBE_CONTEXT", ""),
		APIPort:                  getEnv("PORT", "8080"),
		LLMProvider:              llmProvider,
		LLMURL:                   llmURL,
		LLMModel:                 llmModel,
		LLMAPIKey:                llmAPIKey,
		LLMAWSRegion:             getEnv("LLM_AWS_REGION", ""),
		LLMMaxTokens:             getEnvInt("LLM_MAX_TOKENS", 0),
		LiteLLMMetricsAPIKey:     getEnv("LITELLM_METRICS_API_KEY", ""),
		GatewayHistoryDSN:        resolveGatewayHistoryDSN(),
		ServingHistoryDSN:        resolveServingHistoryDSN(),
		PlacementHistoryDSN:      resolvePlacementHistoryDSN(),
		FootprintDSN:             resolveFootprintDSN(),
		CostHistoryDSN:           resolveCostHistoryDSN(),
		CostHistoryRetention:     os.Getenv("COST_HISTORY_RETENTION"),
		CostHistoryFill:          os.Getenv("COST_HISTORY_FILL") != "false",
		CostHistoryRetentionSize: os.Getenv("COST_HISTORY_RETENTION_SIZE"),
		PrometheusURL:            getEnv("PROMETHEUS_URL", ""),
		PrometheusTenant:         getEnv("PROMETHEUS_TENANT", ""),

		FootprintScalewaySecretKey:      getEnv("FOOTPRINT_SCALEWAY_SECRET_KEY", ""),
		FootprintScalewayOrganizationID: getEnv("FOOTPRINT_SCALEWAY_ORGANIZATION_ID", ""),
		FootprintScalewayProjectIDs:     splitList(getEnv("FOOTPRINT_SCALEWAY_PROJECT_IDS", "")),
		FootprintRetentionDays:          getEnvInt("FOOTPRINT_RETENTION_DAYS", 400),
		FootprintBackfillDays:           getEnvInt("FOOTPRINT_BACKFILL_DAYS", 90),
		SpotMarketURL:                   getEnv("SPOT_MARKET_URL", ""),
		FootprintEstimateBoaviztaURL:    getEnv("FOOTPRINT_ESTIMATE_BOAVIZTA_URL", ""),
		FootprintEstimateGridURL:        getEnv("FOOTPRINT_ESTIMATE_GRID_URL", ""),
		FootprintEstimateLifetimeYears:  getEnvFloat("FOOTPRINT_ESTIMATE_LIFETIME_YEARS", 6),

		LiteLLMConfigMapNamespace: getEnv("LITELLM_CONFIGMAP_NAMESPACE", ""),
		LiteLLMConfigMapName:      getEnv("LITELLM_CONFIGMAP_NAME", ""),
		LiteLLMConfigMapKey:       getEnv("LITELLM_CONFIGMAP_KEY", "config.yaml"),
		OllamaURL:                 ollamaURL, // Keep for backward compatibility
		OllamaModel:               ollamaModel,
		PricingProvider:           strings.ToLower(strings.TrimSpace(getEnv("PRICING_PROVIDER", ""))),
		ScalewayZone:              strings.TrimSpace(getEnv("SCALEWAY_ZONE", "")),
		AWSRegion:                 strings.TrimSpace(getEnv("AWS_REGION", "")),
		AWSAccessKeyID:            getEnv("AWS_ACCESS_KEY_ID", ""),
		AWSSecretAccessKey:        getEnv("AWS_SECRET_ACCESS_KEY", ""),
		AWSSessionToken:           getEnv("AWS_SESSION_TOKEN", ""),
		AgentHistoryFile:          getEnv("AGENT_HISTORY_FILE", "/tmp/karpenter-optimizer-history.json"),
		Debug:                     getEnvBool("DEBUG", false),
		APIAuthToken:              getEnv("API_AUTH_TOKEN", ""),
		MCPAuthToken:              strings.TrimSpace(getEnv("MCP_AUTH_TOKEN", "")),
		PublicURL:                 getEnv("PUBLIC_URL", ""),
	}
}

// OnScaleway is true when nodes are priced from Scaleway's list. EC2 prices,
// Spot data and instance types do not apply then.
func (c *Config) OnScaleway() bool { return c != nil && c.PricingProvider == "scaleway" }

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return defaultValue
}

func getEnvFloat(key string, defaultValue float64) float64 {
	if value := os.Getenv(key); value != "" {
		if parsed, err := strconv.ParseFloat(value, 64); err == nil {
			return parsed
		}
	}
	return defaultValue
}

func getEnvBool(key string, defaultValue bool) bool {
	if value := os.Getenv(key); value != "" {
		return value == "true" || value == "1" || value == "yes" || value == "on"
	}
	return defaultValue
}

// resolveGatewayHistoryDSN returns the Postgres DSN for durable gateway cost
// history. An explicit GATEWAY_HISTORY_DSN wins; otherwise the DSN is composed
// from GATEWAY_HISTORY_DB_{HOST,PORT,USER,DATABASE} plus
// GATEWAY_HISTORY_DB_PASSWORD (the password is passed via a CNPG Secret in the
// chart). Returns "" when no host is set, which selects the in-memory store.
func resolveGatewayHistoryDSN() string {
	if dsn := os.Getenv("GATEWAY_HISTORY_DSN"); dsn != "" {
		return dsn
	}
	host := os.Getenv("GATEWAY_HISTORY_DB_HOST")
	if host == "" {
		return ""
	}
	port := getEnv("GATEWAY_HISTORY_DB_PORT", "5432")
	u := &url.URL{
		Scheme: "postgres",
		Host:   netHost(host, port),
	}
	if user := os.Getenv("GATEWAY_HISTORY_DB_USER"); user != "" {
		password := os.Getenv("GATEWAY_HISTORY_DB_PASSWORD")
		if password != "" {
			u.User = url.UserPassword(user, password)
		} else {
			u.User = url.User(user)
		}
	}
	db := os.Getenv("GATEWAY_HISTORY_DB_NAME")
	if db == "" {
		db = os.Getenv("GATEWAY_HISTORY_DB_DATABASE")
	}
	if db != "" {
		u.Path = "/" + db
	}
	return u.String()
}

// resolveServingHistoryDSN returns the Postgres DSN for durable serving
// history. An explicit SERVING_HISTORY_DSN wins; otherwise the gateway
// history DSN (explicit or composed) is reused so both histories share one
// CNPG instance. Returns "" when nothing is configured (in-memory only).
func resolveServingHistoryDSN() string {
	if dsn := os.Getenv("SERVING_HISTORY_DSN"); dsn != "" {
		return dsn
	}
	return resolveGatewayHistoryDSN()
}

// resolvePlacementHistoryDSN returns the Postgres DSN for durable placement
// history: PLACEMENT_HISTORY_DSN, else the serving-history DSN (which falls
// back to the gateway's). "" keeps placement history in memory only.
func resolvePlacementHistoryDSN() string {
	if dsn := os.Getenv("PLACEMENT_HISTORY_DSN"); dsn != "" {
		return dsn
	}
	return resolveServingHistoryDSN()
}

// resolveFootprintDSN returns the Postgres DSN for the provider footprint
// history: FOOTPRINT_DSN, else the gateway history DSN. "" keeps it in
// memory only.
func resolveFootprintDSN() string {
	if dsn := os.Getenv("FOOTPRINT_DSN"); dsn != "" {
		return dsn
	}
	return resolveGatewayHistoryDSN()
}

func resolveCostHistoryDSN() string {
	if dsn := os.Getenv("COST_HISTORY_DSN"); dsn != "" {
		return dsn
	}
	return resolveGatewayHistoryDSN()
}

// splitList splits a comma-separated value, dropping blanks.
func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// netHost joins host and port, leaving a bare host when port is empty.
func netHost(host, port string) string {
	if port == "" {
		return host
	}
	return host + ":" + port
}
