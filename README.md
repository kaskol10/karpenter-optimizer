# Karpenter Optimizer

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![Go Report Card](https://goreportcard.com/badge/github.com/kaskol10/karpenter-optimizer)](https://goreportcard.com/report/github.com/kaskol10/karpenter-optimizer)
[![CI](https://github.com/kaskol10/karpenter-optimizer/workflows/CI/badge.svg)](https://github.com/kaskol10/karpenter-optimizer/actions)
[![Release](https://img.shields.io/github/release/kaskol10/karpenter-optimizer.svg)](https://github.com/kaskol10/karpenter-optimizer/releases)

💰 **Cost optimization tool for Karpenter NodePools**. Analyzes Kubernetes cluster usage and provides AI-powered recommendations to reduce AWS EC2 costs while maintaining performance.

Karpenter Optimizer helps you optimize your Karpenter NodePool configurations by analyzing actual cluster usage and providing intelligent, cost-effective instance type recommendations. Get visual before/after comparisons showing cost and resource savings.

## ✨ Features

- 🎯 **Automatic Workload Discovery**: Automatically fetch workloads from your Kubernetes cluster
- 🩺 **What needs attention**: the Overview opens with a ranked list of what is down, stuck, at risk or costs more than it has to, each with its evidence and a link to act on it: nodes that are down and what is stuck on them, pods that cannot start, drains that budgets block, model servers and gateway in trouble, nearly empty nodes and what keeps them, GPU nodes that are idle or hardly work, risky Spot types, oversized NodePools, and Jobs or scanners that download the same over and over. It also says what it could not check
- 📈 **Cluster Trends**: CPU, memory, GPU-memory and cost trend sparklines on the Overview (1h/6h/24h) from a background sampler; per-node age badges in the Topology view
- 📊 **Real-time Node Usage**: See the CPU and memory pods request on each node with interactive charts
- 🗺️ **Topology View**: Semantic zoom from a Cluster map (every node a tile with its monthly cost and its workloads as cells on CPU, memory and GPU strips, filled as far as each one is really used; small squares above 60 nodes; grouped by NodePool, marked by a lens: requests, capacity type, age, cost, serving health, disruption) to a NodePool, a node and a single GPU, each level with its own URL. With metrics-server or Prometheus it shows requested vs actually used (idle requests hatched, a Usage lens), flags workloads whose replicas all sit on one node or zone, and gives each node an actions menu (copy kubectl commands, open pod logs). A **drain simulator** shows where each pod on the chosen nodes would land, what would not fit and the monthly saving, and a **placement planner** answers "where can 2 replicas of a 40 GiB model go?" (both approximate and read-only). **Time travel** replays the cluster at any moment of the last day (`?time=`) or compares now with then (`?compare=`): launched nodes ringed green, removed ones drawn as dashed ghosts with Karpenter's reason, moved pods listed, all on a timeline marked with every launch, termination and move. Bird’s-eye view of pods on nodes with segment sizes by CPU or memory requests (grouped by NodePool); GPU nodes additionally get a dedicated GPU requests section (memory-based under HAMi), with each physical GPU drawn as a memory tank (pods stacked, free on top) and a per-node fragmentation line ("66 GiB free, largest single gap 38 GiB"). A **Will it fit?** box takes a size and highlights every GPU with that much free on one card (`?fit=40GiB`, shareable), and pod names are click-to-copy (`namespace/name`)
- 🏗️ **NodePool Analysis**: Analyze existing Karpenter NodePool configurations for accurate before/after comparisons
- 💡 **NodePool Recommendations**: the cheapest nodes that hold each NodePool's pods, within the limits the NodePool sets, with the risk, the alternatives and the NodePool change to copy. Optional explanations from a language model (Ollama/LiteLLM/VLLM/AWS Bedrock)
- 💰 **AWS Pricing Integration**: Real-time pricing from AWS Pricing API for accurate cost calculations
- 🔄 **Spot or on-demand?**: what each NodePool would cost with every node on Spot, or every node on-demand
- 📈 **Cost Savings Analysis**: Detailed cost breakdown showing potential savings per NodePool and cluster-wide
- 🖥️ **Modern Web UI**: React-based interface with real-time updates and progress tracking
- 🚨 **Disruption Tracking**: See why Karpenter leaves each node as it is (disruption budgets, do-not-disrupt pods, Spot consolidation off) and what that costs, and follow blocked deletions
- 🔌 **MCP server**: ask an AI assistant "what is wrong with the cluster?" or "would three more pods of 4 GiB fit?". Nine read-only tools at `/mcp`, off until you set a token. See [Connect an AI assistant](#connect-an-ai-assistant-mcp)
- 🔔 **Alerting Engine**: Opt-in condition monitoring (cost spike, blocked disruptions, serving under pressure, gateway errors, serving pod offline) with a pending→firing→cleared state machine and fan-out to **ntfy, Discord, Slack, or a generic JSON webhook** — all channels SSRF-validated (public http(s) only, no redirects, resolve-then-pin). Configure via the UI's Alerts settings or `GET/PUT /api/v1/alerts/config`; channel URLs are treated as credentials (masked in the API, stored in a secret/state file)
- 📡 **Prometheus `/metrics` Exporter**: Opt-in (`METRICS_ENABLED` / `metrics.enabled`) text-0.0.4 endpoint exposing cluster, per-NodePool, serving-pod, LiteLLM gateway, and disruption gauges (`karpenter_optimizer_*`) — refreshed by the existing samplers, so a scrape makes zero extra Kubernetes or AWS Pricing API calls. Works with the chart's optional ServiceMonitor
- 💾 **Durable Serving History**: per-pod serving samples persisted to Postgres/CNPG (same instance as the gateway cost history) when `SERVING_HISTORY_DSN` (or `GATEWAY_HISTORY_DB_*`) is set — the Serving tab's trend window gains **7d** alongside 1h/6h/24h, surviving restarts; without a DSN it stays in-memory as before
- 🌗 **Dark/Light Theme**: sun/moon toggle in the header (persisted, defaults to system preference, no flash on first paint) — every view, chart, and table is themed through semantic tokens
- 🖼️ **Polished UI States**: consistent empty-state cards with retry actions, loading skeletons that avoid layout shift, and error banners with retry across every tab
- ⌘ **Command palette** (⌘K / Ctrl+K): jump to any page, node, pod, GPU or model by typing part of its name, or type `drain <node>`, `logs <pod>` or `fit 40GiB 3`. The header also shows one status line: cluster connection, Karpenter, last refresh and firing alerts
- 🧾 **Spend**: what each namespace and workload cost over 7, 30 or 90 days, a month or a day, filtered by namespace or a regular expression, with nodes, volumes, load balancers and internet traffic, and as CSV. No DaemonSet. See [What the cluster costs](docs/costs.md)
- 💰 **Costs**: where a month of the cluster goes, by namespace and workload: what is really used, what is requested and not used, the free room on nodes and the volumes no pod uses. The same map for the estimated footprint. What changed since the days before, and which workloads moved it
- 📏 **Requests**: what each workload requests next to what it used over up to 14 days, a request that would fit, and the nodes that could go with it (needs Prometheus)
- 💾 **Storage**: what the cluster's volumes cost, how much of them holds data and which ones no pod uses. EBS list prices need no AWS key; how full a volume is comes from Prometheus (optional), also for one whose pods do not run now
- 🧭 **Three areas**: **Cluster** (Overview, Costs, Nodes, Topology, Storage, Disruptions), **Inference** (Serving, Gateway) and **Optimize** (Savings, Recommendations, Requests). Every page has its own path (`/cluster/topology`, `/inference/gateway`) and an area remembers the page you last had open in it. Old `?tab=` links still work: they redirect to the new paths
- 🔍 **Cluster-Wide Log Explorer**: a **Logs** drawer over any page (header button, or a pod's Logs link in Topology and Serving, `?logs=namespace/name`). Pick **any pod** in the cluster and read/analyze its logs — container selection, tail/since/previous-container controls, search with match highlighting, and AI (or built-in heuristic) analysis of error lines with actionable recommendations. Karpenter's structured error logs get the dedicated Karpenter analysis; everything else is analyzed generically
- 🎮 **GPU Allocation Visualization**: See GPU count, memory, and allocation per node, pod, and cluster (allocation-based, no DCGM/Prometheus). GPU count/memory read from node labels (`nvidia.com/gpu.count`, `nvidia.com/gpu.memory`); HAMi/KAI memory partitioning aware (`nvidia.com/gpumem` + `hami.io/vgpu-devices-allocated`) — when HAMi is detected, GPU usage is reported as **memory % in use** plus a **GPU pod** count (fractional-GPU friendly)
- 🤖 **LLM Serving Health**: A "Serving" tab probes in-cluster vLLM/sglang pods to show inference health — model, KV cache %, running/waiting, TTFT (mean/p95), end-to-end latency (mean/p95), preemptions, token throughput, and request rate. Each card shows a one-glance status (OK/Busy/Slow/Under pressure) with fix hints, where the model runs (node, instance type, GPU model, and the specific GPU card UUID on HAMi/KAI clusters), one row per model with a **Needs attention** triage list on top, an estimated **cost per 1M tokens** per model (its replicas' share of their nodes' GPUs at the node's price) compared with what a hosted API charges for the same model (OpenRouter's public price list, fetched daily; hidden without internet egress), an estimated **traffic headroom** before KV-cache pressure (fitted from serving history), and collapsible per-metric trend sparklines (1h/6h/24h) with a "last issue seen" marker for historical traceability
- 🚦 **LiteLLM AI-Gateway Health**: when LiteLLM proxy pods are detected, the **Inference → Gateway** page shows a **LiteLLM Gateway** card — fleet-wide in-flight requests, admission queue, 503 rejections, error rate, E2E p95, gateway **overhead** p95 (isolates gateway cost from model latency), requests/s, cumulative spend, and a breakdown table you can **split by App / API key / Team** (`metadata_trace_name` / `api_key_alias` / `team_alias`; it opens on the one that names who sends the requests) — per calling dimension: total tokens split input/output, requests, tokens/s, spend; the **Models** view shows per-model latency + spend with **expandable rows** revealing which apps/keys/teams use each model. The **Flow** view draws it as a Sankey: apps (or API keys, or teams) on the left, models on the right, bands sized by tokens or spend, with the largest flows listed underneath. A **Usage by day** dashboard tracks per-day spend and token usage (UTC, 00:00–23:59) over 7/14/30 days — stacked bars with the five largest teams, apps or keys and the others, any of which can be followed from day to day, plus a per-day table with the largest one and its share. Below it, **Team usage** reads LiteLLM's metrics from Prometheus (`PROMETHEUS_URL`): pick a team, model alias, API key and range (this month, 24 h, 7 or 30 days) to see spend against the team budget, requests, error rate and 429s, spend per day by model, tokens per day (input, cached, output), one row per API key, time to first token and fallback share per model, and the deployments LiteLLM routes to with their state next to the vLLM/sglang replicas serving them. A **routing map** draws who calls which alias, which deployment serves it and where that runs (vLLM pods in this cluster, another host, or an external API); click any team, key, alias, deployment or host to light up its paths, see its split, and filter the card by it. Outages still receiving traffic, fallbacks, duplicate deployments, throttled teams and budgets nearly spent are flagged on the map. On the Serving page, a model reached through LiteLLM shows the teams and apps calling it, its request rate and error rate. Set `LITELLM_METRICS_API_KEY` if the proxy's `/metrics` requires auth (LiteLLM ≥ v1.85.0); a 401/403 shows an actionable hint instead of failing
- 🏢 **On-Prem / No-Karpenter Mode**: Gracefully degrades when Karpenter is absent — cluster-wide stats, GPU view, and "n/a" costs instead of errors
- 📦 **Helm Chart**: Production-ready Helm chart for easy Kubernetes deployment
- ⚡ **Kubernetes Native**: Uses Kubernetes API directly - no Prometheus required

## 📸 Screenshots

### Cluster Overview
![Cluster Overview](docs/images/clusterOverview.png)

*What needs attention, then the size and cost of the cluster (sample data)*

### NodePool Recommendations
![NodePool Recommendation](docs/images/nodePoolRecommendation.png)

*Detailed NodePool recommendations with before/after comparisons and cost savings*

### Nodes
![Nodes](docs/images/nodes.png)

*Each node by NodePool: really used, requested and free, its pods and its cost a month (example data)*

### Why nodes stay
![Why nodes stay](docs/images/node-holds.png)

*What keeps Karpenter from removing or replacing each node, in its own words, with what the node costs (example data)*

### Node Disruption Tracking
![Node Disruptions](docs/images/nodeDisruption.png)

*Monitor Karpenter node disruptions and identify blocked deletions with PDB visibility*

Auto-refreshes every 60s (toggleable). Shows how much a stuck node is still costing (`$X/hr`, spot-aware) plus a cluster-level "still billed" summary, and lists recently-terminated nodes from the `disruptions/recent` endpoint. Node/PDB/pod names are click-to-copy.

### Costs
![Overview](docs/images/overview.png)

*The Overview: what needs attention, and what the month pays for (example data)*

![Workloads](docs/images/workloads.png)

*Each workload: what it really uses, of what it requests, and what it costs (example data)*

![Costs](docs/images/costs.png)

*Each namespace is as large as what it costs, and filled as far as that is really used (example data)*

![What changed](docs/images/cost-changes.png)

*What changed since the days before, and which workloads moved it (example data)*

### Requests
![Requests](docs/images/requests.png)

*What is used inside what is requested, with a mark where the request would fit (example data)*

### Storage
![Storage](docs/images/storage.png)

*Every volume as a tank: as wide as it is large, filled as far as it holds data (example data)*

### Topology (GPU lanes)
![Topology GPU](docs/images/topologyGpu.png)

*Pod-on-node topology with per-GPU placement lanes under HAMi — each physical card gets its own memory lane*

### LLM Serving Health
![Serving Health](docs/images/servingHealth.png)

*Inference health per vLLM/sglang pod (status badge, KV cache, TTFT/E2E, throughput) plus the LiteLLM Gateway card with spend/token breakdowns and a usage-by-day dashboard (1h/6h/24h/7d trends)*

### Dark Theme
![Serving Health (dark)](docs/images/servingDark.png)

*The same Serving view in dark mode — the theme toggle (header) is persisted and defaults to your system preference*

### Alerting Settings
![Alerts Settings](docs/images/alertsConfig.png)

*Opt-in alerting: cost spikes, blocked disruptions, serving under pressure, gateway errors, and offline pods → ntfy / Discord / Slack / webhook (SSRF-validated, URLs masked)*

## Architecture

![Architecture Diagram](docs/images/ArchitectureDiagram.png)

Karpenter Optimizer is a two-tier application:

- **Backend**: Go-based REST API server with Kubernetes integration
- **Frontend**: React web application with interactive charts and visualizations

For detailed architecture documentation, see [docs/architecture.md](docs/architecture.md).

## 🗺️ Roadmap

We're actively working on improving Karpenter Optimizer. Here's what's coming next:

- Multi-cluster Support - Manage and compare recommendations across multiple Kubernetes clusters
- Enhanced filtering - Filter recommendations by cost savings, instance types and capacity types
- Export Recommendations - Export recommendations as YAML manifests for easy application
- Performance Improvements - Optimize API response times for large clusters
- Historical Cost Tracking - Track cost trends over time and measure actual savings
- Machine Learning Predictions - ML-based workload forecasting and proactive (predictive) optimization
- Cost Allocation - Show costs by namespace, team, or label for better chargeback
- Scheduled Recommendations - Automated daily/weekly optimization reports via email or Slack, Discord...
- Policy Engine - Define optimization policies and constraints (e.g., never use spot for production)

### Community-Driven

We welcome community input! If you have ideas or feature requests, please:
- Open an issue on [GitHub](https://github.com/kaskol10/karpenter-optimizer/issues)
- Join our [Discussions](https://github.com/kaskol10/karpenter-optimizer/discussions)
- Contribute via pull requests

## 🚀 Quick Start

### Prerequisites

- A Kubernetes cluster. Recommendations and disruptions need Karpenter; costs, storage, right-sizing and the rest work without it
- kubectl configured with cluster access
- (Optional) Ollama instance for AI-powered explanations
- (Optional) IRSA (IAM Roles for Service Accounts) configured for EKS clusters (recommended)
- Frontend and backend images from the same release. The Helm chart does this; mixing an older backend with a newer frontend is not supported (Topology reports it instead of guessing)

## Quick Install

### Using Helm (Recommended)

```bash
helm repo add karpenter-optimizer https://kaskol10.github.io/karpenter-optimizer
helm repo update
helm install karpenter-optimizer karpenter-optimizer/karpenter-optimizer \
  --namespace karpenter-optimizer \
  --create-namespace
```

See the [Helm chart documentation](charts/karpenter-optimizer/README.md) for detailed configuration options.

**Keep the costs per day.** What the cluster cost over 7, 30 or 90 days (Spend), what changed, and the days of use behind right-sizing need a Postgres database. Without one they are in memory and a restart loses them. The chart can make a small one, when the [CloudNativePG operator](https://cloudnative-pg.io/documentation/current/installation_upgrade/) is installed in the cluster:

```bash
helm install karpenter-optimizer karpenter-optimizer/karpenter-optimizer \
  --namespace karpenter-optimizer \
  --create-namespace \
  --set database.enabled=true \
  --set usage.prometheusUrl=http://prometheus-operated.monitoring:9090
```

or it can use one that you have, from a Secret with its address:

```bash
kubectl -n karpenter-optimizer create secret generic optimizer-postgres \
  --from-literal=dsn='postgres://user:password@host:5432/dbname?sslmode=require'
helm install ... --set database.existingSecret=optimizer-postgres
```

To upgrade, pass your values file again, or `--reset-then-reuse-values` (Helm 3.14 or later). Not `--reuse-values`: it keeps the images of the old release and fails when the new one has more settings.

`usage.prometheusUrl` is optional, but what is really used, right-sizing, traffic and its cost come from Prometheus. How long the costs are kept: `costHistory.retention` and `costHistory.retentionSize`. How the amounts are made and which metrics they need: [What the cluster costs](docs/costs.md).

### Using Docker

```bash
docker run -d \
  --name karpenter-optimizer \
  -p 8080:8080 \
  -v ~/.kube/config:/root/.kube/config:ro \
  ghcr.io/kaskol10/karpenter-optimizer:latest
```

### Local Development

**Backend:**

```bash
# Install dependencies
go mod download

# Run the API server
go run ./cmd/api
```

**Frontend:**

```bash
cd frontend
npm install
npm start
```

The API will be available at `http://localhost:8080` and the frontend at `http://localhost:3000`

**Environment Variables:**
- `KUBECONFIG`: Path to kubeconfig file (default: `~/.kube/config`)
- `KUBE_CONTEXT`: Kubernetes context to use (optional)
- `PORT`: Port for the API server (default: 8080)
- `OLLAMA_URL`: URL to Ollama instance for AI explanations (optional)
- `OLLAMA_MODEL`: Ollama model to use (default: `granite4:latest`)
- `LLM_PROVIDER`: `ollama`, `litellm` or `bedrock` (auto-detected from `LLM_URL`, except `bedrock` which must be set explicitly)
- `LLM_URL` / `LLM_MODEL` / `LLM_API_KEY`: generic LLM configuration superseding the `OLLAMA_*` variables
- `LLM_AWS_REGION`: AWS region for Bedrock, if different from the default AWS region (optional; the `bedrock` provider signs Converse API requests with the AWS default credential chain — e.g. IRSA on EKS — so it needs no URL or API key, just `bedrock:InvokeModel` permissions and `LLM_MODEL` set to a model or inference profile ID). The standard AWS SDK endpoint variables (`AWS_ENDPOINT_URL`, `AWS_ENDPOINT_URL_BEDROCK_RUNTIME`) are honored for VPC endpoints or gateways; set `AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true` in hardened deployments to pin the SDK to the regional AWS endpoints.
- `LLM_MAX_TOKENS`: response token cap for Bedrock requests (optional; unset = the model's default maximum) — set it to bound the worst-case cost per request
- `LITELLM_METRICS_API_KEY`: Bearer token for the LiteLLM proxy `/metrics` endpoint (optional; required by LiteLLM ≥ v1.85.0). When the gateway's metrics endpoint answers 401/403, the Serving tab shows an actionable hint pointing at this variable
- `GATEWAY_HISTORY_DSN`: Postgres DSN for durable LiteLLM gateway cost history (e.g. a CNPG cluster; optional). Empty = an in-memory history that resets on restart. Alternatively set `GATEWAY_HISTORY_DB_HOST` / `PORT` / `USER` / `NAME` + `GATEWAY_HISTORY_DB_PASSWORD` and the DSN is composed for you (the Helm chart uses this so the password comes from the CNPG credentials secret)
- `GATEWAY_HISTORY_RETENTION_HOURS`: how long to keep gateway cost history (default: 720 = 30 days)
- `GATEWAY_USAGE_RETENTION_DAYS`: how long to keep gateway usage per team, API key and model (default: 400 days). Stored in the `GATEWAY_HISTORY_DSN` database; in memory without it
- `FOOTPRINT_SCALEWAY_SECRET_KEY` / `FOOTPRINT_SCALEWAY_ORGANIZATION_ID`: turn on the **Provider footprint** card: carbon (kg CO2e) and water (m³) per day and product, as Scaleway's Environmental Footprint API reports them for the organization (optional; both are needed). The key needs only the `EnvironmentalImpactReadOnly` permission set. Karpenter Optimizer estimates none of these figures; without a provider that publishes them the card is hidden
- `FOOTPRINT_SCALEWAY_PROJECT_IDS`: comma-separated project IDs to limit the footprint to (optional; default: every project of the organization)
- `FOOTPRINT_DSN`: Postgres DSN for the footprint history (optional; defaults to `GATEWAY_HISTORY_DSN`). Without a database it is held in memory and read again from the provider on start
- `COST_HISTORY_DSN`: Postgres that keeps the cost per day behind "What changed" on the Costs page, and the last 14 days of container usage behind the Requests page (default: the gateway history database; in memory without one)
- `COST_HISTORY_RETENTION` / `COST_HISTORY_RETENTION_SIZE`: how long the cost per day is kept, as in Prometheus: by time (`4d`, `2w`, `1y`; default `400d`), by size (`500MB`, `50GB`; default: no limit), or whichever is first. The oldest whole days are deleted for good, never today. The size counts the rows and their index, about 600 bytes per workload and day. On disk Postgres can take two or three times that, because it reuses the room of old rows later, so leave some
- `COST_HISTORY_FILL`: fill the days before a new cost history, 30 at most, from what Prometheus still has (default `true`; needs `PROMETHEUS_URL` and kube-state-metrics with the labels of nodes). See [docs/costs.md](docs/costs.md#the-days-before-the-install)
- `FOOTPRINT_RETENTION_DAYS` / `FOOTPRINT_BACKFILL_DAYS`: days of footprint history to keep (default 400) and how far back the first collection reaches (default 90)
- `FOOTPRINT_ESTIMATE_BOAVIZTA_URL`: turn on the **Estimated footprint: AWS nodes** card: Karpenter Optimizer's own carbon estimate for the cluster's AWS nodes, kept apart from what a provider reports (optional; needs `PROMETHEUS_URL` too). The URL is a [BoaviztAPI](https://github.com/Boavizta/boaviztapi) server; the Helm chart can run one as a sidecar. European regions only (not London), because the estimate needs how the country generated its electricity each day
- `FOOTPRINT_ESTIMATE_LIFETIME_YEARS`: years the hardware's manufacturing footprint is spread over (default: 6)
- `FOOTPRINT_ESTIMATE_GRID_URL`: Energy-Charts API with the electricity generated per source (default: `https://api.energy-charts.info`). Only a country code and dates are sent
- `SERVING_HISTORY_DSN`: Postgres DSN for durable serving-history samples (optional). Empty = in-memory only (trend windows capped at `HISTORY_WINDOW_HOURS`). When set, the Serving tab's trend selector gains a **7d** option and history survives restarts. Reuses the gateway's `GATEWAY_HISTORY_DB_*` parts when no explicit DSN is set, so both histories can share one CNPG instance
- `SERVING_HISTORY_RETENTION_HOURS`: how long to keep durable serving samples (default: 168 = 7 days)
- `PRICING_PROVIDER`: whose list prices nodes are costed with, `aws` or `scaleway`. When it is not set, it is the cloud that most nodes run in, read once at the start; with `AWS_REGION` and `SCALEWAY_ZONE` it is the same. Costs and the log say so when what you set is not where the nodes run. If the nodes do not say, it is AWS in `eu-west-1`. Scaleway: fr-par-3 costs more than the other zones of Paris. The public catalogue at `api.scaleway.com` is read every 4 hours; no key is needed and nothing about the cluster is sent. Costs are in EUR and `SPOT_MARKET_URL` is ignored. Only costs are covered: instance type recommendations are for EC2. Chart values `config.pricing.*`
- `PLACEMENT_HISTORY_HOURS`: how much placement history the Topology time travel keeps (default 24, max 72, `0` turns the sampler off). In memory, and also in Postgres when a database is configured, so it survives restarts
- `PLACEMENT_HISTORY_DSN`: Postgres for the placement history. Optional: without it the serving-history DSN is used, then the gateway's (the chart's `database.enabled: true` covers all three)
- `PLACEMENT_HISTORY_INTERVAL_SECS`: how often placement is sampled (default 120, minimum 30). Each sample lists every node and pod once, like opening the Topology tab
- `SPOT_MARKET_URL`: current EC2 Spot prices and interruption rates, from [canispot.ai](https://canispot.ai) (`https://canispot.ai`) or a server with the same API (optional; off by default because it is an outside service). Spot nodes are then priced at the market price instead of 40% of on-demand, and the Topology tab gains an **Interruption rate** lens. Rates that AWS published over 30 days ago are not shown; prices still are. Read hourly; only the AWS region is sent. Not for China regions. Chart value `spotMarket.url`
- `PROMETHEUS_URL`: in-cluster Prometheus to read actual usage from (optional). Recommendations use it only to not size a pool below what its pods really use. The Topology tab then shows each pod's p95 CPU and memory over 24h next to its request (idle requests hatched) and GPU memory in use from the DCGM exporter. Without it, live usage comes from metrics-server when installed. It also feeds the Gateway team dashboard from the LiteLLM metrics that Prometheus scrapes. Chart value `usage.prometheusUrl`. Grafana Mimir works too: point it at the query-frontend with the `/prometheus` prefix (`http://mimir-query-frontend.mimir.svc:8080/prometheus`) and set the tenant below
- `LITELLM_CONFIGMAP_NAMESPACE` / `LITELLM_CONFIGMAP_NAME`: the ConfigMap holding the LiteLLM proxy `config.yaml`, for the Gateway page's fallback map (optional; `LITELLM_CONFIGMAP_KEY`, default `config.yaml`). Only the routing is read: model groups, aliases, fallbacks and router settings. Chart values `litellmConfig.namespace` / `litellmConfig.configMapName` / `litellmConfig.key`; the chart adds a Role in that namespace allowing `get` on that ConfigMap only
- `PROMETHEUS_TENANT`: sent as the `X-Scope-OrgID` header on every query to `PROMETHEUS_URL`, for multi-tenant APIs such as Grafana Mimir (optional). Chart value `usage.prometheusTenant`
- `METRICS_ENABLED`: enable the Prometheus `/metrics` exporter (`true`/`1`, default off → `/metrics` 404s). Chart value: `metrics.enabled`
- Alerting is configured at runtime via the UI or `GET/PUT /api/v1/alerts/config` (persisted to `alerts.stateFile`), or chart values `alerts.enabled` / `alerts.urls` (comma-separated `type=url` channel entries — keep secrets out of git in prod)

**Pricing note:** Cost estimates use live AWS Pricing API results when available. Instance-type discovery filters AWS Pricing index entries to the configured region and uses AWS `processorArchitecture` metadata to distinguish ARM from x86 types. Dated fallback snapshots queried 2026-10-19 are available for selected `us-east-1` USD and China-region CNY instance types; they may become stale and should be refreshed periodically. Snapshots are only used when pricing cannot be queried, and not when the Pricing API explicitly returns no product. The US snapshot is not reused for other commercial regions. Without `SPOT_MARKET_URL` a Spot node is taken to cost 40% of its on-demand price, the median of what common types cost in 10 regions on 2026-12-29. Most cost 20% to 50%, and some regions far less, so the Costs page then shows the range the cluster is likely in.

## 📖 Documentation

- [Quick Start Guide](QUICKSTART.md) - Get started in minutes
- [Deployment Guide](docs/deployment.md) - Detailed deployment instructions
- [What the cluster costs](docs/costs.md) - Costs by namespace and workload: what to set up, how they are made, what is not in them
- [IRSA Setup Guide](docs/irsa-setup.md) - Configure IAM Roles for Service Accounts (EKS)
- [Architecture Documentation](docs/architecture.md) - System architecture details
- [API Reference](docs/api-reference.md) - Complete API documentation
- [Contributing Guide](CONTRIBUTING.md) - How to contribute
- [Security Policy](SECURITY.md) - Security reporting
- [Adopters](ADOPTERS.md) - Organizations using Karpenter Optimizer
- [Helm Chart Docs](charts/karpenter-optimizer/README.md) - Helm installation guide

### Example Workload JSON

```json
[
  {
    "name": "web-app",
    "namespace": "default",
    "cpu": "500m",
    "memory": "512Mi",
    "gpu": 0,
    "labels": {}
  },
  {
    "name": "ml-training",
    "namespace": "ml",
    "cpu": "4",
    "memory": "16Gi",
    "gpu": 1,
    "labels": {
      "karpenter.sh/capacity-type": "on-demand"
    }
  }
]
```

## API Endpoints

### Interactive API Documentation

**Swagger UI**: Access interactive API documentation at `/api/swagger/index.html`.

**Local Development:**
```bash
# Start the API server
go run ./cmd/api

# Access Swagger UI at:
# http://localhost:8080/api/swagger/index.html
```

**Via Ingress (Production):**
When deployed with ingress enabled:
- **Frontend**: `https://your-ingress-host/` (root path)
- **Backend API**: `https://your-ingress-host/api/*` (all API endpoints)
- **Swagger UI**: `https://your-ingress-host/api/swagger/index.html`

The ingress routes:
- `/` → Frontend container (port 80)
- `/api/*` → Backend container (port 8080)

**Dynamic Host Detection:**
Swagger automatically detects the request host and scheme (http/https) from ingress headers (`X-Forwarded-Host`, `X-Forwarded-Proto`), so API calls from Swagger UI will work correctly whether accessed directly or through ingress.

### Generate Swagger Documentation

```bash
# Generate Swagger docs (requires swag CLI: go install github.com/swaggo/swag/cmd/swag@latest)
make swagger
```

### Core Endpoints

- `GET /api/v1/health` - Health check endpoint
- `GET /api/v1/config` - Get API configuration
- `POST /api/v1/analyze` - Analyze workloads and get recommendations
- `GET /api/v1/recommendations` - Get NodePool recommendations based on cluster usage
- `POST /api/v1/recommendations` - Generate recommendations (alias for GET)
- `GET /api/v1/recommendations/cluster-summary` - Get recommendations with AI explanations
- `GET /api/v1/recommendations/cluster-summary/stream` - Get recommendations with SSE progress updates
- `GET /api/v1/namespaces` - List all Kubernetes namespaces
- `GET /api/v1/workloads?namespace=<namespace>` - List workloads in a namespace
- `GET /api/v1/workloads/:namespace/:name` - Get specific workload details
- `GET /api/v1/nodepools` - List all Karpenter NodePools
- `GET /api/v1/nodepools/:name` - Get specific NodePool details
- `GET /api/v1/nodepools/recommendations` - Get NodePool recommendations
- `GET /api/v1/nodes` - Get nodes with usage data
- `GET /api/v1/topology` - Get nodes with scheduled pods and per-pod requests (topology view)
- `GET /api/v1/serving/gateway/routing?range=7d` - LiteLLM routing and fallbacks: model groups, aliases, the fallback chain of each group, retry and cooldown settings and the issues found, read from the proxy's ConfigMap (`LITELLM_CONFIGMAP_*`), next to the fallbacks taken and why (from Prometheus, when set). API keys and prices are never returned
- `GET /api/v1/serving/gateway/dashboard?team=&model=&key=&range=month` - LiteLLM team dashboard (spend and budget, requests and errors, spend and tokens per day, one row per API key, latency per model), read from Prometheus (`PROMETHEUS_URL`)
- `GET /api/v1/alerts/status` - Whether alerting is on and which conditions are firing (`{enabled, firing: [{id, title, severity, since}]}`), for the header status strip
- `GET /api/v1/topology/history?at=<unix|RFC3339>` - The topology as recorded at the latest placement sample at or before `at` (same node shape; cost at today's prices, no usage)
- `GET /api/v1/topology/events?since=6h` - Node launches, terminations (with the Karpenter disruption reason, read when the node left, and how it went: `lifecycle[]` of disrupted → drain failed ×N → instance terminating → removed, plus `goneAt`, when the Node object was deleted) and pod moves between placement samples, plus the recorded range
- `GET /api/v1/cluster/summary` - Get cluster-wide statistics
- `GET /api/v1/serving` - Inference health for detected vLLM/sglang serving pods (model, KV cache %, running/waiting, TTFT, E2E latency, preemptions, throughput split into input/output, request rate, node/GPU placement, GPU neighbours, estimated hourly `cost` per replica, and the hosted `hostedPrice` for the same model when known)
- `GET /api/v1/serving/history?window=6h` - Per-pod serving metric trends (sampled every 60s) + last time each pod was unhealthy; in-memory by default, durable Postgres/CNPG when `SERVING_HISTORY_DSN` is set (adds a `7d` window)
- `GET /api/v1/serving/gateway` - LiteLLM AI-gateway health: fleet-wide in-flight/queue/503/error/latency (E2E + overhead p95)/spend + usage breakdowns split by **app / API key / team** (`metadata_trace_name` / `api_key_alias` / `team_alias`), each with per-model detail (tokens split input/output); `null` when no LiteLLM proxy is detected
- `GET /api/v1/serving/gateway/history?split=app&window=14d` - Per-day LiteLLM gateway cost & token usage by split dimension (or fleet total); in-memory by default, durable CNPG Postgres when enabled
- `GET /api/v1/serving/gateway/usage?month=2026-12&team=acme` - LiteLLM usage per API key, model and day for a period: input, cached input and output tokens, requests, failures, spend with and without cache, time to first token. Read only from the store
- `GET /api/v1/disruptions` - Get node disruption information
- `GET /api/v1/disruptions/recent` - Get recent node deletions
- `GET /api/v1/disruptions/holds` - Why Karpenter leaves each node as it is, with its cost and free room
- `GET /api/v1/pods?namespace=` - List pods as compact summaries (status, readiness, containers, restarts, Karpenter flag) for the Log Explorer picker
- `GET /api/v1/pods/logs?namespace=&pod=&container=&tailLines=&sinceSeconds=&previous=` - Container logs for any pod (no Karpenter gate)
- `POST /api/v1/logs/analyze` - Analyze a Karpenter JSON error line or a block of generic container logs (LLM when configured, built-in heuristic classifier otherwise)
- `POST /api/v1/karpenter/logs/analyze` - Analyze Karpenter error logs (Karpenter-JSON only; the Karpenter pod log gate is unchanged)
- `GET /api/v1/alerts/config` - Alerting config (channel URLs masked); 503 when alerts are not configured
- `PUT /api/v1/alerts/config` - Replace the alerting config (conditions, reminder interval, channels); masked URLs are preserved
- `POST /api/v1/alerts/test` - Send a test alert through every configured channel
- `GET /metrics` - Prometheus text-0.0.4 gauges (only when `METRICS_ENABLED=true`; 404 otherwise)

For complete API documentation with request/response schemas, see the [Swagger UI](http://localhost:8080/api/swagger/index.html) or generate the docs with `make swagger`.


## Connect an AI assistant (MCP)

The app has an [MCP](https://modelcontextprotocol.io) server at `/mcp` (Streamable HTTP), so an assistant can answer questions about the cluster. It is off until you give it a token:

```bash
kubectl create secret generic karpenter-optimizer-mcp \
  --namespace karpenter-optimizer --from-literal=mcp-auth-token="$(openssl rand -hex 32)"
helm upgrade karpenter-optimizer karpenter-optimizer/karpenter-optimizer --reset-then-reuse-values \
  --set mcp.authTokenSecret=karpenter-optimizer-mcp \
  --set mcp.publicUrl=https://karpenter-optimizer.example.com
```

Outside Kubernetes, set `MCP_AUTH_TOKEN` and, for full links in the answers, `PUBLIC_URL`.

Claude Code:

```bash
claude mcp add --transport http karpenter-optimizer https://karpenter-optimizer.example.com/mcp \
  --header "Authorization: Bearer $MCP_AUTH_TOKEN"
```

Clients with a JSON file (the name of the keys differs a little between clients):

```json
{
  "mcpServers": {
    "karpenter-optimizer": {
      "type": "http",
      "url": "https://karpenter-optimizer.example.com/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

| Tool | Question | Arguments |
|------|----------|-----------|
| `whats_wrong` | What needs attention, the most urgent first? | |
| `explain_node` | What is this node, is it healthy, what runs on it, what does it cost? | `node` |
| `explain_costs` | Where does the money go, how much of it is really used, what is its footprint, and what changed? Or what did the last days cost? | `namespace`, `days`, `find` (a regular expression) (optional) |
| `find_savings` | Where can I pay less, which NodePools can run on cheaper nodes, and what do I change? | `nodepool` (optional) |
| `right_size` | Which workloads ask for more or less than they use, and what should they ask for? | `namespace`, `workload` (optional) |
| `explain_storage` | Which volumes are filling up, unused or far too large, and what do they cost? | `namespace` (optional) |
| `can_it_fit` | Do pods of this size fit now, and where? | `cpu`, `memory_gib`, `gpus` or `gpu_memory_gib`, `replicas` |
| `what_changed` | Which nodes came and went, and which pods moved? | `hours` (24) |
| `inference_status` | How are the model servers and the gateway? | `model` (optional) |

- **Read-only.** No tool changes the cluster or the settings of the app.
- **Answers are short text**, say what is measured and what is estimated, and link to the page with the details.
- **Its own token.** `API_AUTH_TOKEN` does not open `/mcp`: the UI hands that token to every browser that loads it.
- **What the assistant sees goes to its model provider**: names of nodes, namespaces and pods, sizes, costs and error messages. API keys, team names and logs are not in any answer.

If a sign-in proxy (oauth2-proxy, Cloudflare Access) stands in front of the app, let `/mcp` through it; the token protects it.

## Recommendation Output

Each recommendation includes:

- **Name**: Nodepool name
- **Instance Types**: Recommended EC2 instance types
- **Capacity Type**: Spot or on-demand
- **Architecture**: amd64 or arm64
- **Size Range**: Min and max node count
- **Resource Requirements**: CPU and memory ranges based on actual pod resource requests
- **Estimated Cost**: Hourly cost estimate
- **Current State**: Actual NodePool configuration (if found in cluster)
- **Reasoning**: Explanation of the recommendation
- **Matched Workloads**: Workloads that match this nodepool

## Visual Comparison Features

The frontend provides comprehensive before/after comparisons:

- **Cost Comparison**: Current vs recommended costs with savings percentage
- **Node Comparison**: Current vs recommended node counts with reduction metrics
- **Annual Savings**: Projected annual cost savings
- **Per-Nodepool Breakdown**: Detailed charts showing cost and node differences for each nodepool
- **Interactive Charts**: Bar charts and visualizations using Recharts

## Kubernetes Native Approach

Karpenter Optimizer uses the Kubernetes API directly to analyze your cluster:

1. **Node Usage Calculation**: Calculates CPU and memory usage from scheduled pods
2. **Real-time Data**: Uses current cluster state - no external metrics required
3. **Accurate Recommendations**: Bases recommendations on actual resource allocations and node capacity

### How It Works

- Reads pod resource requests directly from Kubernetes API
- Calculates node usage by summing pod requests on each node
- Analyzes NodePool configurations and actual node instances
- Provides recommendations based on actual capacity vs usage

## Kubernetes Integration


### NodePool Analysis

The tool fetches existing Karpenter NodePool configurations:

- **Automatic Discovery**: Lists all NodePools in your cluster
- **Configuration Parsing**: Extracts instance types, capacity types, limits, and requirements
- **Before/After Comparison**: Uses actual NodePool configs as the "before" state
- **Cost Calculation**: Estimates costs based on actual instance types

## Development

### Project Structure

```
.
├── cmd/
│   ├── api/            # Backend API server
│   │   └── main.go
│   └── cli/            # CLI tool
│       └── main.go
├── internal/
│   ├── agent/          # Cost-optimization agent
│   ├── api/            # HTTP handlers
│   ├── awspricing/     # AWS Pricing API client
│   ├── config/         # Configuration
│   ├── kubernetes/     # Kubernetes client
│   ├── ollama/         # LLM client (Ollama/LiteLLM/VLLM/Bedrock)
│   └── recommender/    # Recommendation logic
├── frontend/           # React frontend
│   ├── src/
│   │   ├── components/
│   │   │   ├── ClusterFacts.jsx
│   │   │   ├── CostSummary.jsx
│   │   │   ├── DisruptionTracker.jsx
│   │   │   ├── LogExplorer.jsx
│   │   │   ├── NeedsAttention.jsx
│   │   │   ├── NodesPage.jsx
│   │   │   ├── RecommendationsPage.jsx
│   │   │   ├── WorkloadsPage.jsx
│   │   │   ├── serving/        # Serving tab (ServingHealth, ServingCard, GatewayCard, ...)
│   │   │   └── topology/       # Topology tab (TopologyView, NodeCard, GPULaneBar, ...)
│   │   ├── hooks/              # usePolling, useUrlParam
│   │   ├── lib/                # api, pollingClock, servingStatus, servingPlacement, ...
│   │   └── App.jsx
│   └── package.json
├── examples/           # Example files
│   └── workloads.json
└── go.mod
```

### Building

```bash
# Build backend
go build -o bin/karpenter-optimizer-api ./cmd/api

# Build CLI
go build -o bin/karpenter-optimizer ./cmd/cli

# Build frontend
cd frontend
npm run build
```

### Docker Deployment

```bash
# Build and run with docker-compose
docker-compose up --build

# Or build individually
docker build -t karpenter-optimizer-api .
docker build -t karpenter-optimizer-frontend ./frontend
```

## Usage Examples

### Example 1: Get NodePool Recommendations

1. Start the backend with Kubernetes access:
   ```bash
   KUBECONFIG=~/.kube/config go run ./cmd/api
   ```

2. Open the frontend at `http://localhost:3000`

3. Open **Optimize → Recommendations**

4. Review each NodePool before and after, its risk, and copy the NodePool change

### Example 2: Analyze Cluster Usage

1. Start backend with Kubernetes access:
   ```bash
   KUBECONFIG=~/.kube/config go run ./cmd/api
   ```

2. The recommendations automatically analyze actual pod resource requests and node usage

3. View the comparison charts showing current vs recommended costs

### Example 3: Compare with Existing NodePools

1. Ensure Kubernetes access is configured
2. The tool automatically fetches existing NodePool configurations
3. Recommendations show "before" (actual NodePools) vs "after" (recommended)
4. View detailed cost and node count comparisons


## 🤝 Contributing

We welcome contributions! Please see our [Contributing Guide](CONTRIBUTING.md) for details.

- 🐛 [Report a Bug](https://github.com/kaskol10/karpenter-optimizer/issues/new?template=bug_report.md)
- 💡 [Request a Feature](https://github.com/kaskol10/karpenter-optimizer/issues/new?template=feature_request.md)
- 💬 [Join Discussions](https://github.com/kaskol10/karpenter-optimizer/discussions)
- 📝 [Submit a Pull Request](https://github.com/kaskol10/karpenter-optimizer/compare)

## 🌟 Adopters

See [ADOPTERS.md](ADOPTERS.md) for a list of organizations using Karpenter Optimizer. If you're using it, please add your organization via pull request!

## 📄 License

This project is licensed under the Apache License 2.0 - see the [LICENSE](LICENSE) file for details.

## 🔒 Security

For security vulnerabilities, please see [SECURITY.md](SECURITY.md).

## 🙏 Acknowledgments

Karpenter Optimizer is heavily influenced by [eks-node-viewer](https://github.com/awslabs/eks-node-viewer), a fantastic tool by AWS Labs that I've been using for years. This project builds on that foundation and adds improvements I needed for my Karpenter workflows:

1. **Easy visualization** - Modern React web UI vs CLI-only
2. **Track pods in nodes** - Detailed pod-to-node mapping with resource usage
3. **Clarify node disruptions** - Shows why nodes are blocked (PDBs, constraints)
4. **Focus on Karpenter** - Built specifically for Karpenter NodePools
5. **Current cost opportunities** - AI-powered recommendations with actual savings

---

**Made with ❤️ for the Kubernetes community**
