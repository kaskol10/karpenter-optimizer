# API Reference

Karpenter Optimizer provides a RESTful API for programmatic access to recommendations and cluster data.

## Base URL

- **Local Development**: `http://localhost:8080`
- **In-Cluster**: `http://karpenter-optimizer:8080` (service DNS)
- **Via Ingress**: `https://your-domain.com/api`

## Interactive Documentation

The API includes interactive Swagger/OpenAPI documentation:

- **Swagger UI**: `http://localhost:8080/api/swagger/index.html`
- **OpenAPI Spec**: `http://localhost:8080/api/swagger/doc.json`

## Authentication

Off by default (assumes internal network access). With `API_AUTH_TOKEN` set, every endpoint except `/api/v1/health` asks for `Authorization: Bearer <token>`.

The MCP server at `/mcp` has its own token, `MCP_AUTH_TOKEN`, and answers 404 without one. Its tools are described in the [README](../README.md#connect-an-ai-assistant-mcp).

## Endpoints

### Health Check

```http
GET /api/v1/health
```

Whether the API runs. `prometheus` only says if it is set.

**Response**:
```json
{
  "status": "healthy",
  "service": "karpenter-optimizer",
  "kubernetes": "connected",
  "prometheus": "configured"
}
```

### Where the Numbers Come From

```http
GET /api/v1/sources
```

Whether Prometheus answers, and which of the metrics that are read from it are there. `prometheus` is `connected`, `not-answering` (with the reason in `error`) or `not-configured`. The `state` of a source is `found`, `missing`, `not-found` (right unless the cluster has what it is about, such as GPUs) or `unknown`. `historyDurable` is false when a restart loses the recorded costs.

**Response**:
```json
{
  "prometheus": "connected",
  "historyDurable": true,
  "sources": [
    {
      "id": "node-labels",
      "name": "The type of nodes that are gone",
      "from": "kube-state-metrics, with the labels of nodes",
      "state": "missing",
      "missing": ["kube_node_labels"],
      "hint": "Set metricLabelsAllowlist of kube-state-metrics to nodes=[*]. ..."
    }
  ]
}
```

### Get Cluster Summary

```http
GET /api/v1/cluster/summary
```

Get cluster-wide statistics.

**Response**:
```json
{
  "totalNodes": 10,
  "totalCPU": 40.0,
  "totalMemory": 160.0,
  "usedCPU": 25.5,
  "usedMemory": 80.0,
  "nodePools": 3
}
```

### What Needs Attention

```http
GET /api/v1/attention
```

A ranked list: what is down (`critical`), stuck or at risk (`warning`), and what costs more than it has to (`saving`). Built at most every 15 seconds.

**Response**:
```json
{
  "items": [
    {
      "id": "node-down/node-a",
      "kind": "node-down",
      "severity": "critical",
      "title": "Node node-a is not ready",
      "evidence": ["It stopped reporting to Kubernetes.", "Still waiting to start on another node: shop/web."],
      "basis": "measured",
      "since": "2026-01-01T08:00:00Z",
      "action": "See what is on it",
      "path": "/cluster/topology?node=node-a"
    }
  ],
  "checks": [
    { "name": "Nodes", "ok": true },
    { "name": "NodePool sizes", "ok": false, "note": "still being worked out" }
  ],
  "checkedAt": "2026-01-01T12:00:00Z"
}
```

- `kind`: `node-down`, `pods-pending`, `restarting` (five restarts or more, at least one a day on average, the last within a day, and not over: it has not yet run three times longer than between two restarts; or held back by Kubernetes now. The evidence names the liveness or startup probe that Kubernetes restarted it for, or that failed around the last stop, from the events), `not-ready` (runs, but not ready for 15 minutes or more, with the readiness probe's failures), `oom-killed` (within a week), `restarted-together` (four pods or more of several namespaces within five minutes, in the last day), `drain-blocked`, `serving-offline`, `serving-pressure`, `gateway`, `alert`, `spot-risk`, `gpu-idle` (no pod uses the GPUs of the node), `gpu-quiet` (pods hold them, and they worked under 5% of the last 24 hours; needs the DCGM exporter in Prometheus), `gpu-quiet-week` (the same over the hours of the last 7 days, for GPU nodes that are never a day old; only without the other two), `node-nearly-empty` (Karpenter nodes at least a day old whose pods request, and use, under 20% of the CPU and of the memory; one item for each NodePool), `price-rise` (a list price is higher than some days ago), `cost-rise` (the cluster, or a namespace, cost at least 20% more in the last 7 whole days than in the 7 before; it takes 14 recorded days) or `saving`.
- `severity`: `critical` (down), `warning` (stuck or at risk), `saving`, or `info`: nothing is wrong and nothing to do. That is what pods that wait for a GPU node are at an hour when GPU nodes ran on two of the last 7 days or fewer, or at a weekend when they did not run a week ago either; when they usually do run then, the `warning` says so (needs the DCGM exporter in Prometheus).
- `basis`: `measured` for what was observed, `estimated` for what was worked out.
- `costPerHour`: what it costs while it lasts, or what the saving is worth, when known.
- `path`: the page of this app to open.
- `checks`: what the list is based on. An empty `items` only means "all fine" for the checks with `ok: true`.

### Every saving

```http
GET /api/v1/savings/all
```

Every way found to pay less, the largest first. Works without Karpenter.

```json
{
  "savings": [{
    "kind": "empty-node", "title": "Node batch-1 of NodePool batch is nearly empty",
    "perMonth": 73, "upTo": true,
    "how": "Let its pods run on other nodes; Karpenter then removes it.",
    "mind": ["ci/controller only runs on nodes with team=ci."],
    "action": "See what is on it", "path": "/cluster/topology?node=batch-1"
  }],
  "costPerMonth": 1200, "currency": "USD", "pending": [], "missing": [], "checkedAt": "2026-01-02T03:04:05Z"
}
```

- `kind`: `idle-gpu`, `quiet-gpu` (GPUs that worked under 5% of the last 24 hours or, for nodes that do not run all day, of the hours they ran in the last 7 days), `gpu-hours` (hours of the day in which GPUs ran and none ever worked in the last 7 days), `empty-node`, `spare-node`, `cheaper-nodes`, `right-size`, `right-size-pool` (a NodePool on other nodes, once its pods request what fits), `quiet-workloads` (pods that received at most 10 MB a day on each of the last days and hardly used the CPU), `unasked-model` (a model whose servers ran on at least three of the last 7 days and counted no request), `empty-balancers` (load balancers whose Services select no pod), `shared-balancers` (ALBs of Ingresses, or load balancers of Services with only the ports 80 and 443, that could be one: always `upTo`), `downloads` (pods that came and went in a namespace and received 100 GB or more in a day), `unused-volumes` or `large-volumes`.
- `onlyIf`: what has to be true for it to cost anything, when that is not known. It is in no cost of the cluster.
- `costPerMonth` is the cluster of now. `recorded` (`from`, `to`, `days`, `costPerMonth`) is only there when the last whole days really cost something else, because nodes come and go.
- `perMonth` is an estimate at today's prices. With `upTo` it is what the thing costs now, and how much of it can go is yours to say.
- **Do not add them up**: two of them can empty the same node.
- `pending` names what is still being worked out (ask again), `missing` what could not be.

### NodePool Savings

```http
GET /api/v1/savings?refresh=true
```

Every NodePool now and as recommended. Worked out in the background every 25 minutes, and at most every 10 minutes when asked; `refresh=true` (optional) does it again. The first run takes up to about 30 seconds. `503` with `code: karpenter_not_found` without Karpenter.

**Response**: `nodePools` (the objects of [NodePool recommendations](#get-nodepool-recommendations)), `cost` (`current`, `recommended`, `savings` per hour, `costUnknown`, `currency`), `asOf` and `spotMarket`. Recommendations carry three more fields, here and in the other recommendation endpoints:

- `risk` (`low`, `medium`, `high`) and `riskReasons`: how often AWS takes the Spot type back, few types to choose from, a pool on very few nodes, estimated prices.
- `patch`: the NodePool change. `path` is where the block is (`spec.template.spec.requirements`), `before` and `after` are YAML. Only the instance types change.

`nearlyEmpty` is `true` on a NodePool, with or without a recommendation, whose pods request, and use, under 20% of its CPU and of its memory. Pools with GPU nodes, or with pods that could not be read, never have it.

### List NodePools

```http
GET /api/v1/nodepools
```

List all NodePools with actual node data.

**Response**:
```json
[
  {
    "name": "general-pool",
    "instanceTypes": ["m5.large", "m5.xlarge"],
    "capacityType": "spot",
    "nodes": [
      {
        "name": "node-1",
        "instanceType": "m5.large",
        "cpuUsage": 1.5,
        "memoryUsage": 4.0
      }
    ]
  }
]
```

Each NodePool with priced nodes also has `capacityWhatIf`: what its current nodes
cost per hour now, all on Spot and all on-demand.

```json
{
  "spotNodes": 0,
  "onDemandNodes": 2,
  "current": { "perHour": 0.38, "source": "aws-pricing-api" },
  "allSpot": { "perHour": 0.15, "source": "spot-market" },
  "allOnDemand": { "perHour": 0.38, "source": "aws-pricing-api" },
  "byType": [
    { "instanceType": "c5.xlarge", "spotNodes": 0, "onDemandNodes": 2, "spotPerHour": 0.075, "onDemandPerHour": 0.19,
      "spotSource": "spot-market", "interruption": { "band": 0, "label": "<5%" } }
  ]
}
```

`perHour` is `null` when a node in the total has no price. `source` is the least
certain price in the total: `spot-estimate` means Spot was taken as 40% of on-demand
because no Spot market is configured (`SPOT_MARKET_URL`).

### Get NodePool Recommendations

```http
GET /api/v1/nodepools/recommendations
```

Get recommendations for all NodePools.

**Response**:
```json
[
  {
    "nodePoolName": "general-pool",
    "currentNodes": 5,
    "currentInstanceTypes": ["m5.large (3)", "m5.xlarge (2)"],
    "currentCPUUsed": 12.5,
    "currentCPUCapacity": 20.0,
    "currentMemoryUsed": 40.0,
    "currentMemoryCapacity": 80.0,
    "currentCost": 0.48,
    "recommendedNodes": 4,
    "recommendedInstanceTypes": ["m5.xlarge"],
    "alternativeInstanceTypes": ["m5a.xlarge", "m6i.xlarge"],
    "pricingSource": "spot-market",
    "interruption": "5-10%",
    "recommendedTotalCPU": 16.0,
    "recommendedTotalMemory": 64.0,
    "recommendedCost": 0.384,
    "costSavings": 0.096,
    "costSavingsPercent": 20.0,
    "reasoning": "AI-generated explanation...",
    "architecture": "amd64",
    "capacityType": "spot"
  }
]
```

### Get Cluster Summary Recommendations

```http
GET /api/v1/recommendations/cluster-summary
```

Get cluster-wide recommendations with AI explanations (SSE streaming).

**Query Parameters**:
- `stream` (optional): Enable Server-Sent Events streaming (default: false)

**Response** (non-streaming):
```json
{
  "recommendations": [...],
  "totalCostSavings": 0.5,
  "totalCostSavingsPercent": 15.0
}
```

**Response** (streaming):
Server-Sent Events with progress updates:
```
event: progress
data: {"message": "Analyzing NodePools...", "progress": 25.0}

event: progress
data: {"message": "Generating recommendations...", "progress": 50.0}

event: complete
data: {"recommendations": [...], "totalCostSavings": 0.5}
```

### List Nodes

```http
GET /api/v1/nodes
```

Get all nodes with usage data.

**Response**:
```json
[
  {
    "name": "node-1",
    "instanceType": "m5.large",
    "architecture": "amd64",
    "capacityType": "spot",
    "nodePool": "general-pool",
    "cpuUsage": {
      "used": 1.5,
      "capacity": 2.0,
      "percentage": 75.0
    },
    "memoryUsage": {
      "used": 4.0,
      "capacity": 8.0,
      "percentage": 50.0
    },
    "podCount": 10
  }
]
```

### Topology (pods on nodes)

```http
GET /api/v1/topology
```

Returns every node (same metadata as `/api/v1/nodes`) plus the pods scheduled on that node, with **CPU and memory requests** parsed to floats for visualization.

`leavingSince` (RFC3339, here and on `/api/v1/nodes`) is set on a node that is marked for deletion. It takes no new pods, but it runs and costs money until it is gone, so it is part of the counts and totals.

**Query parameters**:
- `maxPodsPerNode` (optional): Maximum pods returned per node after sorting by CPU request (default `200`, max `1000`). Use this to cap payload size on large nodes.

**Response**:
```json
{
  "count": 2,
  "nodes": [
    {
      "name": "ip-10-0-1-2.ec2.internal",
      "nodePool": "general",
      "instanceType": "m6i.large",
      "capacityType": "on-demand",
      "architecture": "amd64",
      "zone": "us-east-1a",
      "cpuUsage": { "used": 1.2, "allocatable": 1.93, "capacity": 2.0, "percent": 62.0 },
      "memoryUsage": { "used": 4.1, "allocatable": 6.9, "capacity": 8.0, "percent": 59.0 },
      "podCount": 12,
      "pods": [
        {
          "name": "myapp-7d9f8c6b5-xk2j4",
          "namespace": "prod",
          "nodeName": "ip-10-0-1-2.ec2.internal",
          "workloadName": "myapp",
          "workloadType": "deployment",
          "qosClass": "Burstable",
          "requests": { "cpuCores": 0.25, "memoryGiB": 0.5 }
        }
      ]
    }
  ]
}
```

Pods in terminal phases (`Succeeded`, `Failed`) are omitted.

With `SPOT_MARKET_URL` set, Spot nodes also carry how often AWS took back their
instance type in the region over the last month, and the response names the source:

```json
{
  "nodes": [{ "capacityType": "spot", "interruption": { "band": 3, "label": "15-20%", "change7d": 1 } }],
  "spotMarket": { "source": "canispot.ai", "asOf": "2026-12-22T02:28:01Z", "interruptionAsOf": "2026-12-18T23:38:55Z" }
}
```

`band` goes from 0 (<5%) to 4 (>20%); `change7d` is the change in bands over a week
and is left out when unknown. `asOf` dates the prices and `interruptionAsOf` the rates,
which AWS publishes separately. When the rates are over 30 days old, or their date is
unknown, `interruptionAsOf` and every `interruption` are left out. `spotMarket` is `null` when it is off or its data is
over a week old.

### Get Node Disruptions

```http
GET /api/v1/disruptions
```

Nodes that are being removed now: marked for deletion, or that Karpenter failed to drain.

**Response**:
```json
{
  "count": 1,
  "disruptions": [
    {
      "nodeName": "node-1",
      "nodePool": "general-pool",
      "reason": "FailedDraining",
      "isBlocked": true,
      "blockingReason": "Blocked by 1 PDB(s)",
      "nodeStillExists": true
    }
  ],
  "summary": { "blockedCount": 1, "activeCount": 0 }
}
```

### Get Nodes That Left

```http
GET /api/v1/disruptions/recent?hours=24
```

Nodes that are gone, the latest first, and why: `reason` is Karpenter's word, such as `Empty`, `Underutilized`, `Drifted` or `SpotInterrupted`, and empty when no event says it. Read from events, which Kubernetes often keeps for an hour only.

### Get What Holds Nodes

```http
GET /api/v1/disruptions/holds
```

Every Karpenter node with what keeps it: every disruption budget and `karpenter.sh/do-not-disrupt` pod that does so now, read from the cluster, and the other reasons Karpenter gave in its events of the last two hours. `why` is the reason that weighs most: `budget`, `annotation`, `blocked`, `policy`, `spot-off`, `spot-choice`, `other` or `fits`, and missing when nothing is known. `complete` is false when the budgets could not be read: then they are from the events too, which name one at a time, so there can be more. `freePerMonth` is the part of the cost that no pod holds.

**Response**:
```json
{
  "currency": "USD",
  "checkedAt": "2026-01-01T10:00:00Z",
  "complete": true,
  "nodes": [
    {
      "name": "node-1",
      "nodePool": "general",
      "instanceType": "m6g.xlarge",
      "capacityType": "spot",
      "why": "budget",
      "holds": [
        {
          "kind": "budget",
          "object": "shop/db",
          "covers": 1,
          "message": "PodDisruptionBudget shop/db allows no eviction now",
          "lastSeen": "2026-01-01T09:55:00Z"
        }
      ],
      "costPerMonth": 52.5,
      "freePerMonth": 12.1
    }
  ]
}
```

### List LLM Serving Pods

```http
GET /api/v1/serving
```

Discovers in-cluster LLM serving pods (vLLM/sglang, matched by image or command) and probes each for inference health. Each pod is enriched with its node placement. Results are cached 15s server-side to bound probe load.

**Response**:
```json
{
  "pods": [
    {
      "namespace": "prod",
      "name": "vllm-0",
      "backend": "vllm",
      "online": true,
      "model": "meta-llama/Llama-3-8B",
      "kvCachePercent": 42.5,
      "prefixCacheHitPercent": 61.3,
      "promptTokensCached": 1840000,
      "running": 3,
      "waiting": 0,
      "preemptions": 0,
      "ttftSeconds": 0.21,
      "ttftP95Seconds": 0.55,
      "e2eSeconds": 1.4,
      "e2eP95Seconds": 2.1,
      "tokensPerSec": 120.0,
      "requestsPerSec": 2.4,
      "node": "ip-10-0-1-2.ec2.internal",
      "nodeHostname": "ip-10-0-1-2.ec2.internal",
      "nodeInstanceType": "g5.2xlarge",
      "gpuModel": "NVIDIA-A10G",
      "gpuCapacity": 1,
      "gpuDevices": [
        { "uuid": "GPU-b3d6e634-2050-5cca-daf2-1777c4e3ed51", "model": "NVIDIA", "memoryMiB": 45000, "index": 0 }
      ]
    }
  ],
  "models": [
    {
      "namespace": "prod", "model": "meta-llama/Llama-3-8B", "days": 7, "replicaHours": 168,
      "inputTokens": 410000000, "cachedTokens": 250000000, "outputTokens": 12000000, "requests": 98000,
      "cost": 168.5, "costPerMTok": 0.4, "currency": "USD"
    }
  ],
  "modelsLoading": false,
  "waiting": [{ "namespace": "prod", "name": "llama-70b-0", "noNode": true }],
  "stopped": [
    {
      "namespace": "prod", "model": "meta-llama/Llama-3-70B", "days": 5, "replicaHours": 60,
      "inputTokens": 90000000, "cachedTokens": 0, "outputTokens": 4000000, "requests": 21000, "counted": true,
      "workloads": ["llama-70b"], "cost": 240, "costSince": "2026-01-05", "currency": "USD"
    }
  ]
}
```

`waiting` are the LLM servers that do not run yet. `noNode` is true while no node has taken the pod, which is normal when GPU nodes only run in working hours; otherwise it is being started on its node.

`models` is what each model that runs now did in the last 7 days, from the counters of its servers in Prometheus (`PROMETHEUS_URL`, with vLLM, vLLM-Omni or SGLang scraped; empty without). Tokens, requests and hours are measured. `cost` is estimated: the price of its replicas now for the hours they ran; it is left out when a replica has no price, and `costPerMTok` also without tokens. `inputTokens` include `cachedTokens`, those found in the prefix cache. It is read every 30 minutes; `modelsLoading` is true until the first time.

`stopped` is the same for the models that no server serves now, such as those on GPU nodes that are off at night, the most expensive first. Their `cost` is another one: what the cost history recorded for their `workloads` in the last 7 UTC days, today included, from `costSince` on. It is left out when nothing was recorded, or when a workload served more than one model in those days. `counted` is false when a server did not count its requests on every day it ran: no requests says nothing then.

Placement fields (`node`, `nodeInstanceType`, `gpuModel`, `gpuCapacity`) are filled from node labels and may be empty when the node lacks them. `nodeHostname` is the node's `kubernetes.io/hostname` label (falls back to the node name); it is the friendly identifier shown on the serving cards, while `node` stays the raw node name used by `kubectl`. `gpuDevices` lists the specific physical GPU cards a pod occupies (from the HAMi/KAI `hami.io/vgpu-devices-allocated` annotation) and is only present on HAMi/KAI clusters — it is omitted for standard whole-GPU pods.

### Get Serving History

```http
GET /api/v1/serving/history?window=6h
```

Returns per-pod time-series of inference health sampled every 60s (in-memory, default 6h retention, capped at 24h), plus the last time each pod was observed unhealthy.

**Query parameters**:
- `window` (optional): trend window — `1h`, `6h` (default), `24h`, or a plain seconds count. Capped at `24h`.

**Response**:
```json
{
  "window": "6h",
  "pods": [
    {
      "namespace": "prod",
      "name": "vllm-0",
      "window": "6h",
      "points": [
        {
          "t": "2026-10-06T14:00:00Z",
          "unix": 1791280800,
          "online": true,
          "kvCachePercent": 42.5,
          "running": 3,
          "waiting": 0,
          "preemptions": 0,
          "ttftSeconds": 0.21,
          "ttftP95Seconds": 0.55,
          "e2eSeconds": 1.4,
          "e2eP95Seconds": 2.1,
          "tokensPerSec": 120.0,
          "requestsPerSec": 2.4
        }
      ],
      "lastIssue": 1791280800
    }
  ]
}
```

`lastIssue` is the Unix timestamp of the most recent sample in the window where the pod was offline, had `waiting > 0`, `preemptions > 0`, or KV cache ≥ 85%; `0` means no issues in the window.

### Get LiteLLM Gateway Health

```http
GET /api/v1/serving/gateway
```

Discovers in-cluster LiteLLM proxy pods (container image or command contains `litellm`) and scrapes each replica's `/metrics`. Aggregates the fleet: counters/gauges are summed, latency quantiles take the worst case across replicas, and rates are derived from counter diffs (nil until the second sample, clamped to 0 on counter reset). Results are cached 15s server-side.

**Response**:
```json
{
  "gateway": {
    "pods": 2,
    "online": true,
    "inFlightRequests": 8,
    "admissionQueued": 3,
    "admissionRejected": 3,
    "totalRequests": 170,
    "failedRequests": 5,
    "errorRatePct": 2.9,
    "recent": {
      "minutes": 60,
      "totalRequests": 420,
      "failedRequests": 12,
      "errorRatePct": 2.86,
      "models": [{ "model": "team/chat", "totalRequests": 400, "failedRequests": 12, "errorRatePct": 3 }]
    },
    "requestsPerSec": 0.42,
    "e2eP95Seconds": 8.6,
    "ttftP95Seconds": 1.8,
    "queueTimeP95Seconds": 0.05,
    "overheadP95Seconds": 0.02,
    "spend": 2.05,
    "models": [
      {
        "model": "gpt-4o",
        "requestsTotal": 130,
        "failedRequests": 1,
        "errorRatePct": 0.8,
        "requestsPerSec": 0.3,
        "tokensPerSec": 420.5,
        "e2eP95Seconds": 8.6,
        "ttftP95Seconds": 1.8,
        "spend": 1.55,
        "apps": [
          { "name": "my-service", "tokensTotal": 90000, "tokensInput": 80000, "tokensOutput": 10000, "spend": 1.40 }
        ],
        "apiKeys": [
          { "name": "Questions Service", "tokensTotal": 60000, "tokensInput": 55000, "tokensOutput": 5000, "spend": 0.90 }
        ],
        "teams": [
          { "name": "Backend", "tokensTotal": 90000, "tokensInput": 80000, "tokensOutput": 10000, "spend": 1.55 }
        ]
      }
    ],
    "apps": [
      { "name": "my-service", "requestsTotal": 120, "tokensTotal": 90000, "tokensInput": 80000, "tokensOutput": 10000, "tokensPerSec": 410.2, "spend": 3.75 }
    ],
    "apiKeys": [
      { "name": "Questions Service", "requestsTotal": 90, "tokensTotal": 60000, "tokensInput": 55000, "tokensOutput": 5000, "tokensPerSec": 280.0, "spend": 2.55 }
    ],
    "teams": [
      { "name": "Backend", "requestsTotal": 120, "tokensTotal": 90000, "tokensInput": 80000, "tokensOutput": 10000, "tokensPerSec": 410.2, "spend": 3.75 }
    ]
  }
}
```

- `gateway: null` when no LiteLLM proxy pod is detected — the frontend hides the Gateway card.
- `authError` (instead of metrics) when `/metrics` returns 401/403: set `LITELLM_METRICS_API_KEY` to the gateway's metrics admin key (LiteLLM has required auth on `/metrics` since v1.85.0).
- `metricsOff` (instead of metrics) when the gateway answers and has no `/metrics` (404): add `prometheus` to `litellm_settings.callbacks` in the LiteLLM config. It is not reported as down.
- `overheadP95Seconds` is the gateway's own processing time (routing/auth/billing) — high relative to `e2eP95Seconds` means the gateway, not the model, is the bottleneck.
- The totals and latencies above count since the gateway's pods started. `recent` has the last hour (`minutes` says how much of it was watched): `totalRequests`, `failedRequests`, `errorRatePct`, `e2eP95Seconds`, `overheadP95Seconds` and the failures of each model. Its latencies are estimated from the histogram buckets of all replicas together, and are left out when no request was timed. `e2eRequests` and `overheadRequests` say how many were: LiteLLM reports its own part for only some requests. Each entry of `models[]` has a `recent` too, with its requests, failures, `e2eP95Seconds` and `ttftP95Seconds` in that time.
- `spend` is cumulative USD attributed by the gateway (resets when the gateway restarts).
- **Split dimensions.** Usage can be grouped three ways, each exposed both as a top-level table and nested under every `models[]` entry:
  - `apps[]` — per calling application (`metadata_trace_name`).
  - `apiKeys[]` — per API-key alias (`api_key_alias`).
  - `teams[]` — per team alias (`team_alias`).

  Each entry is keyed by `name`; requests without a real label value are grouped under `(unattributed)`.
  - Top-level entries report `requestsTotal`, `tokensTotal` / `tokensInput` / `tokensOutput` (prompt vs completion), `tokensPerSec` (counter diff), and `spend`.
  - Nested (per-model) entries report `tokensTotal` / `tokensInput` / `tokensOutput` + `spend`. They are derived from the token/spend series that carry both `model` and the split label; the frontend exposes them via the expandable row on each model. (Per-model request counts are not shown because the request counter is labeled by `requested_model`, not base `model`.)

### Gateway Cost History

```http
GET /api/v1/serving/gateway/history?split=app&window=14d
```

Per-day LiteLLM gateway cost and token usage, grouped by a split dimension.
Days are **UTC (00:00–23:59)**. A background sampler (same 60s interval as the
cluster/serving trend samplers) diffs the gateway's cumulative spend/token
counters each tick and folds the deltas into per-day totals — incremental
rollups, no midnight job. Once a day passes its row is final and is only ever
read from the store (the gateway is never re-queried for closed days); today
updates live as intervals are sampled.

- `split` — `total` | `app` | `apikey` | `team` (default `app`).
- `window` — duration or day count, default `14d`, max `90d` (e.g. `7d`, `30d`).
- Backed by an **in-memory store** by default (resets on process restart); set
  `GATEWAY_HISTORY_DSN` (or the `GATEWAY_HISTORY_DB_*` parts) to use a durable
  Postgres/CNPG store that survives restarts. The Helm chart provisions a small
  CNPG `Cluster` when `database.enabled: true`.
- Counter resets (a gateway replica restarts) clamp the interval diff to 0, so
  a restarted replica under-counts that interval rather than reporting a spike.

**Response**:
```json
{
  "window": "336h0m0s",
  "split": "app",
  "store": "postgres",
  "days": [
    { "day": "2026-10-18", "dayTs": "2026-10-18T00:00:00Z", "value": "my-service", "spend": 3.75, "tokens": 90000 },
    { "day": "2026-10-18", "dayTs": "2026-10-18T00:00:00Z", "value": "other-app", "spend": 1.20, "tokens": 30000 },
    { "day": "2026-10-19", "dayTs": "2026-10-19T00:00:00Z", "value": "my-service", "spend": 2.10, "tokens": 54000 }
  ]
}
```

- `days[]` is ordered by day ascending, then value; `value` is the split
  dimension name (empty for `split=total`).
- `store` is `postgres` or `memory` — the frontend hints accordingly when empty.
- The Serving tab renders this as the **Usage by day** dashboard in the
  Gateway card: stacked bars per day (the five largest values of the active
  Split-by control and the others, spend/tokens toggle) plus a per-day table
  (day / spend / tokens / largest value and its share), with a 7/14/30-day
  window selector.

### Gateway Usage

```http
GET /api/v1/serving/gateway/usage?month=2026-12&team=acme
```

LiteLLM usage per team, API key and model, per UTC day: input, cached input and
output tokens, requests, failures, spend and time to first token. It is read
from the store only; neither LiteLLM nor Prometheus is queried when it is
called, so Prometheus retention does not limit how far back it goes.

The 60s gateway sampler diffs each LiteLLM replica's cumulative counters
(`litellm_input_tokens_metric`, `litellm_input_cached_tokens_metric`,
`litellm_output_tokens_metric`, `litellm_proxy_total_requests_metric`,
`litellm_proxy_failed_requests_metric`, `litellm_spend_metric` and the
`litellm_llm_api_time_to_first_token_metric` histogram) and adds the difference
to the day. A replica that restarts counts from zero again; a replica that
starts between two samples counts in full.

- `month` — `YYYY-MM`, a whole UTC month. Or `from` / `to` — `YYYY-MM-DD`,
  both inclusive. Default: this month to date. At most 400 days.
- `team` — only this team alias.
- `model` — only this model, as callers name it (`requested_model`).
- `key` — only this API key alias. Repeat it for several.
- `keyPrefix` — only API key aliases that start with this. With `key`, a key
  matching either is included.
- Storage: tables `gateway_usage_daily` and `gateway_usage_ttft` in the same
  Postgres as the cost history (`GATEWAY_HISTORY_DSN` or the
  `GATEWAY_HISTORY_DB_*` parts), kept `GATEWAY_USAGE_RETENTION_DAYS` days
  (default 400, so a month can be compared with the same month a year before).
  Without a DSN it is held in memory and lost on restart.
- History starts on `firstDay`, the day this version was first deployed.
  Earlier days cannot be rebuilt.
- `spend` is what LiteLLM charged, with its prices. `spendNoCache` is the same
  usage with cached input charged at the full input price: `spend` plus cached
  tokens times the difference between the input and the cache-read price of
  the model, read from the LiteLLM ConfigMap (`LITELLM_CONFIGMAP_*`) on the day
  of the usage. Without the ConfigMap, or for a model with no price, both are
  equal.
- `ttftP50Seconds` and `ttftP95Seconds` are estimated from the histogram
  buckets, as Prometheus does; `ttftWithin2sPct` is the share of streamed
  requests whose first token came within 2 seconds. All three are `null` when
  nothing was streamed.
- A label LiteLLM has no value for is an empty `name`.

**Response**:
```json
{
  "from": "2026-12-01",
  "to": "2026-12-12",
  "store": "postgres",
  "firstDay": "2026-12-12",
  "totals": {
    "input": 1200000, "cachedInput": 800000, "uncachedInput": 400000,
    "output": 90000, "requests": 420, "failed": 3,
    "spend": 0.0588, "spendNoCache": 0.1044,
    "ttftP50Seconds": 0.42, "ttftP95Seconds": 1.8, "ttftWithin2sPct": 96.2
  },
  "byKey":   [ { "name": "agentic:ana@acme.com:laptop", "input": 900000, "...": "same fields as totals" } ],
  "byModel": [ { "name": "eu/chat", "...": "same fields as totals" } ],
  "byDay":   [ { "name": "2026-12-12", "...": "same fields as totals" } ],
  "prices": {
    "eu/chat": { "inputPerMTok": 0.06, "cachedInputPerMTok": 0.003, "outputPerMTok": 0.36 }
  }
}
```

`byKey` and `byModel` are ordered by spend, then tokens; `byDay` oldest first,
with only the days that have usage. `prices` are today's, in USD per million
tokens, for the models in the answer.

### Provider Footprint

```http
GET /api/v1/footprint?month=2026-03
```

Carbon emissions and water use as the cloud provider reports them for the
account, for a range of UTC days. Karpenter Optimizer estimates none of these
figures: it stores what the provider publishes and adds it up.

- `month` — a calendar month, `YYYY-MM`. Or:
- `from` / `to` — first and last UTC day, `YYYY-MM-DD`, both inclusive.
  Default: this month to date. At most 400 days.

```json
{
  "enabled": true,
  "provider": "scaleway",
  "from": "2026-03-01",
  "to": "2026-03-15",
  "store": "postgres",
  "firstDay": "2025-12-16",
  "lastDay": "2026-03-14",
  "collectedAt": "2026-03-15T06:00:02Z",
  "totals": { "kgCO2e": 14.2, "m3Water": 0.011 },
  "byDay": [{ "day": "2026-03-01", "kgCO2e": 1.1, "m3Water": 0.0008 }],
  "byCategory": [{ "name": "instances", "kgCO2e": 9.4, "m3Water": 0.009 }],
  "bySku": [{ "name": "/instance/server/<type>/<zone>", "category": "instances", "kgCO2e": 8.7, "m3Water": 0.008 }]
}
```

- `enabled` is `false`, with empty lists, when no provider is configured. Set
  `FOOTPRINT_SCALEWAY_SECRET_KEY` and `FOOTPRINT_SCALEWAY_ORGANIZATION_ID` to
  read Scaleway's Environmental Footprint API. The key needs only the
  `EnvironmentalImpactReadOnly` permission set.
- `kgCO2e` is kilograms of CO₂ equivalent and `m3Water` cubic metres, with the
  provider's own method. Scaleway calculates them (manufacturing, data centre
  overhead and the country's daily energy mix); for GPU Instances the
  electricity part is an average per offer, not the measured load.
- `lastDay` is the newest day held. Providers publish a day late, so it is
  normally yesterday or the day before. `firstDay` is the oldest.
- A collector reads the provider at start and every six hours: 90 days back
  the first time (`FOOTPRINT_BACKFILL_DAYS`), then the new days and the last
  week again, because providers revise their figures. `collectedAt` is the
  last read and `error` what went wrong then, if anything.
- `gpuModels` splits what the provider reported for the cluster's GPU instance
  types between the models that held the GPUs. It is absent until GPU
  placement has been recorded.

  ```json
  "gpuModels": {
    "total": { "kgCO2e": 8.7, "m3Water": 0.008 },
    "byModel": [{ "model": "<model id>", "kgCO2e": 6.1, "m3Water": 0.0056, "gpuShare": 0.7 }],
    "idle": { "kgCO2e": 1.7, "m3Water": 0.0016 },
    "unattributed": { "kgCO2e": 0.9, "m3Water": 0.0008 },
    "firstDay": "2026-03-04",
    "skus": ["/instance/server/<type>/<zone>"]
  }
  ```

  - The provider does not report per model. This split is Karpenter
    Optimizer's: each model gets the fraction of its node's GPU memory that
    HAMi allocated to it (the `hami.io/vgpu-devices-allocated` annotation;
    without HAMi, the whole GPUs it requested over the node's GPUs), weighted
    by the time it held it. `gpuShare` is that fraction over the period.
  - `idle` is capacity no model held. It is never spread over the models.
  - `unattributed` is days the provider reported but for which no placement
    was recorded: before `firstDay`, or while the optimizer was down.
  - `byModel`, `idle` and `unattributed` add up to `total`, which is the sum
    of the provider's rows for `skus`. If other clusters or projects run the
    same instance type in the same zone, their footprint is in `total` too:
    limit the projects with `FOOTPRINT_SCALEWAY_PROJECT_IDS`.
  - Placement is sampled with the serving sampler (`HISTORY_INTERVAL_SECS`)
    into `footprint_gpu_share_daily`. Without a database it is lost on
    restart and cannot be rebuilt.
- Storage: table `footprint_daily` in `FOOTPRINT_DSN` (default: the gateway
  history database), kept `FOOTPRINT_RETENTION_DAYS` days (default 400).
  Without a database it is held in memory and read again on start.

### Estimated Footprint of AWS Nodes

```http
GET /api/v1/footprint/estimate?month=2026-03
```

The carbon and water of the cluster's AWS nodes, **estimated by Karpenter Optimizer**.
AWS does not report these figures, and they are never part of
`/api/v1/footprint`. Same `month` / `from` / `to` parameters.

```json
{
  "enabled": true,
  "from": "2026-03-01",
  "to": "2026-03-15",
  "store": "postgres",
  "firstDay": "2026-03-01",
  "lastDay": "2026-03-14",
  "collectedAt": "2026-03-15T06:00:02Z",
  "lifetimeYears": 6,
  "totals": { "kgCO2e": 9.1, "kgManufacturing": 2.9, "kgElectricity": 6.2, "kWh": 28.4, "m3Water": 0.00057, "nodeHours": 3360 },
  "byDay": [{ "day": "2026-03-01", "kgCO2e": 0.65, "kgManufacturing": 0.21, "kgElectricity": 0.44, "kWh": 2.0, "m3Water": 0.00004, "nodeHours": 240 }],
  "byInstanceType": [{ "instanceType": "m5.large", "region": "eu-west-1", "kgCO2e": 4.2, "kgManufacturing": 1.3, "kgElectricity": 2.9, "kWh": 13.1, "m3Water": 0.00026, "nodeHours": 1680 }],
  "regions": [{ "region": "eu-west-1", "pue": 1.1, "wue": 0.02, "gramsPerKWh": 198.4 }],
  "notEstimated": [{ "instanceType": "m5.large", "region": "us-east-1", "reason": "no_daily_grid_data", "nodeHours": 48 }],
  "measuredGpuHours": 0,
  "assumedLoadHours": 0
}
```

A day in `byDay` with `"provisional": true` comes after `lastDay`: its nodes are known
and its grid intensity is not published yet, or energy-charts.info is down. It uses the
average intensity of the last 7 stored days, is part of the totals, and is worked out again with
the real one later.

For each node: `hours × (manufacturing per hour + kW × PUE × grid intensity of
the day)`. Water is `kWh × WUE`, the litres per kWh of the servers that AWS
publishes for the region.

| Input | Source |
|-------|--------|
| Node hours, instance type, region | Prometheus: kube-state-metrics (`kube_node_info`, `kube_node_labels`) |
| CPU load | Prometheus: node-exporter. 50% when it is missing, counted in `assumedLoadHours` |
| Manufacturing and power | BoaviztAPI, for the instance type at that load. Manufacturing is spread over `lifetimeYears` |
| GPU power | Prometheus: DCGM exporter, when it covers at least half of the node's hours (`measuredGpuHours`). Otherwise Boavizta's fixed figure per card |
| PUE | AWS's published figure for the region (2025), or its geography's average |
| WUE | AWS's published figure for the region (2025), or its average for Europe where it has none (Paris, Milan, Zurich, the European Sovereign Cloud) |
| Grid intensity | Calculated: what each source generated that UTC day ([energy-charts.info](https://www.energy-charts.info), CC BY 4.0) times its emission factor, over the electricity generated |

- Emission factors, in g CO₂e/kWh: the median lifecycle emissions of IPCC AR5
  WGIII Annex III, Table A.III.2 (hard coal 820, gas 490, biomass 230, solar 48,
  geothermal 38, hydro 24, nuclear 12, offshore wind 12, onshore wind 11).
  Lignite (957) and oil (733) are not in that table: they are the fuel's IPCC
  2006 combustion factor at an assumed plant efficiency of 38%. Peat is counted
  as lignite. Sources without a factor ("others", waste) are left out of the
  average. Imports and storage are not counted.
- `enabled` is `false` unless `FOOTPRINT_ESTIMATE_BOAVIZTA_URL` and
  `PROMETHEUS_URL` are set.
- It covers nodes only: no EBS, load balancers, network, control plane or
  managed services. Water is what cools the servers on site, not what was used
  to generate the electricity or make the hardware. Read it as an order of
  magnitude.
- `notEstimated` is node time outside the totals. `reason` is
  `unknown_instance_type` (kube-state-metrics does not export the node labels:
  allow `node.kubernetes.io/instance-type` and `topology.kubernetes.io/region`
  in its `metricLabelsAllowlist`), `no_hardware_profile`,
  `no_daily_grid_data` (regions outside Europe, and London: the source
  lacks most of the UK's generation) or `grid_data_missing` (the
  source has less than 18 hours of a day, or no factor for over 15% of its
  generation, three days after it ended).
- A day is estimated once it is over, its grid data is published and
  Prometheus still holds it from its first hour, so Prometheus must keep at
  least two days. The last week is estimated again on every pass, at start and
  every six hours.
- Outside the cluster it calls only the Energy-Charts API, with a country code
  and dates.
- Storage: table `footprint_estimate_daily`, in the same database and with the
  same retention as the provider footprint.

### Estimated Footprint by Workload

```http
GET /api/v1/footprint/workloads
```

The same **estimate**, for a month of the AWS nodes that run now, by workload.

```json
{
  "enabled": true,
  "kgPerMonth": 30, "usedKgPerMonth": 12, "idleKgPerMonth": 9.5, "gpuIdleKgPerMonth": 0, "unmeasuredKgPerMonth": 0.5,
  "freeKgPerMonth": 8, "unsplitKgPerMonth": 0,
  "nodes": 9, "notEstimated": 1,
  "firstDay": "2026-03-01", "lastDay": "2026-03-14",
  "usageWindow": "p95 over 24h",
  "workloads": [{ "namespace": "shop", "name": "web", "type": "deployment", "pods": 3, "kgPerMonth": 2.4, "usedKgPerMonth": 0.9, "idleKgPerMonth": 1.5, "gpuIdleKgPerMonth": 0, "unmeasuredKgPerMonth": 0 }],
  "checkedAt": "2026-03-15T09:00:00Z"
}
```

- A node counts for the average per hour of its instance type and region, over
  the estimated days of the last 30 (`firstDay` to `lastDay`), times 730 hours.
  Two nodes of one type get the same figure, however busy each one is.
- It is split like the price of the node in `/api/v1/costs`, and the parts mean
  the same. `kgPerMonth` is the workloads, `freeKgPerMonth` and
  `unsplitKgPerMonth` (nodes of unknown size) added up.
- `notEstimated` nodes are not in the figures: no day of their type was estimated.
- Requesting less only lowers the footprint when a node can go, as with the cost.

### Analyze Workloads

```http
POST /api/v1/analyze
```

Analyze workloads and get recommendations (legacy endpoint).

**Request Body**:
```json
{
  "workloads": [
    {
      "name": "app-1",
      "namespace": "default",
      "cpu": 2.0,
      "memory": 4.0
    }
  ]
}
```

**Response**:
```json
{
  "recommendations": [...],
  "totalCost": 0.5
}
```

## Error Responses

All errors follow this format:

```json
{
  "error": "Error message",
  "code": "ERROR_CODE"
}
```

**HTTP Status Codes**:
- `200` - Success
- `400` - Bad Request
- `404` - Not Found
- `500` - Internal Server Error

## Rate Limiting

Currently, there is no rate limiting. Future versions may add rate limiting.

## CORS

CORS is enabled for local development. For production, configure CORS appropriately.

## Examples

### Using cURL

```bash
# Health check
curl http://localhost:8080/api/v1/health

# Get recommendations
curl http://localhost:8080/api/v1/nodepools/recommendations

# Get cluster summary
curl http://localhost:8080/api/v1/cluster/summary
```

### Using JavaScript (Fetch API)

```javascript
// Get recommendations
const response = await fetch('http://localhost:8080/api/v1/nodepools/recommendations');
const recommendations = await response.json();
console.log(recommendations);
```

### Using Go

```go
import "net/http"

resp, err := http.Get("http://localhost:8080/api/v1/health")
if err != nil {
    log.Fatal(err)
}
defer resp.Body.Close()
```

## Swagger/OpenAPI

For complete API documentation with request/response schemas, see:
- **Swagger UI**: `http://localhost:8080/api/swagger/index.html`
- **OpenAPI Spec**: `http://localhost:8080/api/swagger/doc.json`

Generate Swagger docs locally:
```bash
make swagger
```

## Versioning

The API uses URL versioning (`/api/v1/`). Future breaking changes will use `/api/v2/`.

## Support

For API questions or issues:
- [GitHub Issues](https://github.com/kaskol10/karpenter-optimizer/issues)
- [GitHub Discussions](https://github.com/kaskol10/karpenter-optimizer/discussions)

