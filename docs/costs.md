# What the cluster costs, by namespace and workload

This page is for whoever wants to answer "what did this namespace cost in the last 30 days?" with Karpenter Optimizer, also instead of another cost tool: what to set up, how each amount is made, and what is not in it.

It runs as one Deployment, with a small Postgres for the history. There is no DaemonSet: what pods use and send is read from a Prometheus that you have already.

## Set up

1. **A database**, so that a restart does not lose the days: `database.enabled=true` with the CloudNativePG operator, or `database.existingSecret` for one of yours.
2. **Prometheus**: `usage.prometheusUrl`. Without it there are costs, but no traffic, and what is really used only as far as metrics-server knows it. See [which metrics](#metrics).
3. **The price list**: that of AWS or Scaleway, and the region or zone, are read from where most nodes run. To use others, set `config.pricing.provider`, `config.aws.region` or `config.pricing.scalewayZone`. Other clouds have no price list yet. **Show Settings → Node prices** says which one is in use.
4. **Spot prices**, if you use Spot: set `spotMarket.url`. Without it a Spot node is counted at 40% of its on-demand price, which can be far off, and the Costs page says so.

```yaml
# values.yaml
database:
  enabled: true
usage:
  prometheusUrl: http://prometheus-operated.monitoring:9090
costHistory:
  retention: 400d      # as in Prometheus: by time,
  retentionSize: 1GB   # by size, or whichever is first
```

Costs are recorded every half hour from when you install it.

### The days before the install

A few minutes after the first start, the days before it are worked out from what your Prometheus still has, 30 at most, so that Spend does not start empty. They are outlined in the chart, have `prometheus` as `source` in the CSV, and differ from recorded days:

- The prices are those of the day you install it. If a price changed since, those days are not what you paid then.
- The volumes and load balancers are those that are still there. The ones that were deleted are missing.
- There is no internet traffic.
- The day of the install has only the hours from then on.
- What was there is read every half hour, so a job or node that lived for minutes can be missing.

Next to days that were really recorded, at the same prices, the nodes and volumes of a filled day came within 1% on the clusters where we compared them. Reading a day is some ten small queries one after the other. It takes seconds, or about a minute on a Prometheus with little CPU.

This needs kube-state-metrics with the labels of nodes, which say the type of a node that is gone. With kube-prometheus-stack:

```yaml
kube-state-metrics:
  metricLabelsAllowlist:
    - nodes=[*]
```

Without them the days can only be filled as long as every node of that day is still there. The labels are only kept from when you set this, and the log says when they are missing. Prometheus keeps 10 to 15 days unless it is told otherwise, so to replace another cost tool, let both run until this one has the days that you look at. `costHistory.fill: false` turns it off.

## Ask

| | Where |
|---|---|
| A namespace, over 7, 30 or 90 days, a month or a day | **Cluster → Spend** |
| If that is more than in the 7 or 30 days before, or the month before, and because of what | the same page, once both periods were recorded |
| Whether the cost went up a lot, without looking for it | the Overview: "What needs attention" says it when the cluster or a namespace cost at least 20% more in the last 7 whole days than in the 7 before, with what went up the most. For a namespace, that has to be 5% of the cost of the cluster too; under 20 a month nothing is said |
| Which namespace or workload made one day cost more than another | the days on Spend: each bar is split into the five that cost the most, the free room on nodes and everything else. Point at a day to see its amounts. When one namespace is 60% of the cost or more they are split by workload |
| Workloads by a regular expression, such as `^web\|worker$` or `shop/.*` | the search box on Spend. It looks at the name of the workload and at `namespace/name`, upper and lower case alike |
| How much of what they held was really used in those days | the same page: a share for each, and the order "Most not used" |
| Why: what they really use, what they could request, the nodes they run on, their volumes | the links on Spend once it is narrowed down. Workloads, Requests, Nodes, Topology and Storage take the same regular expressions |
| What a team cost in all, its part of the free room included | "Share the free room on nodes" on Spend |
| A spreadsheet, with a line per day and workload | the CSV button on Spend |
| The same from a script | `GET /api/v1/costs/spent?days=30&namespace=shop&find=worker&share=free&format=csv` |
| The same from an AI assistant | `explain_costs` of the [MCP server](../README.md#connect-an-ai-assistant-mcp). Asked for some days, it also says who cost the most on each of them |
| What a month costs at today's size, and how much of it is really used | **Cluster → Costs** |
| What to do about it | **Optimize → Savings** and **Requests** |

Pods count under their workload: the name of a pod, such as `web-7d9c5f6b8-x2x4z`, finds `web`, with the cost of all its pods. Workloads that get a new name each time they start, such as the runners of a CI or the Jobs of a scanner, count as one, with the name they share: three or more in a namespace whose names only differ in an ending that was made up. There is no filter by label.

## How each amount is made

| Amount | How | Goes to |
|---|---|---|
| Nodes | Price of an hour × the hours the node was there | Its pods. Each holds what it requests, or what it uses when that is more, as a share of the CPU and memory that pods can have; half of the price goes by each. On a GPU node all of it goes to the pods that hold the GPUs |
| Free room on nodes | What is left of each node | A line of its own by NodePool or node group, or to the workloads that were on that NodePool or node group when it is shared |
| Volumes | Size × price of the type | The workloads that mount them, or the namespace when no pod does |
| Load balancers | Price of an hour, without traffic | The Service or Ingress that asked for it. Ingresses that share an ALB pay the same part each |
| Internet traffic | GB that a route answered × price of a GB | The HTTPRoute or Ingress. Only for the gateways below |

**Really used**, on Spend, is the part of that cost that did something: CPU and memory used against what the pod holds, GPUs for the time they worked, and volumes as far as they are full. The use is measured, its price is estimated. Free room is not in it, as no workload holds it, and neither is what has no reading. Days before the install have the CPU, memory and GPUs of those days, and the volumes as full as at the install. When the use of more than a tenth of it is not known, the page says of which amount the share is. The day of an upgrade from a version without it is left out.

Prices are public list prices, so no cloud key is needed for the amounts.

### Traffic

What pods send is measured, but the metrics do not say where it went. So traffic only has a cost where a gateway says what it answered to the internet: **Envoy Gateway** and **ingress-nginx**. For pods right behind an ALB or NLB, and for traffic between zones, the Costs page shows the most that it can be, outside of every total. The Scaleway price list has no price for traffic.

What pods receive is measured too, with the pods of Jobs that ran for a minute. Something that downloads the same images over and over shows up there, under "pods that are gone" of its namespace. What the nodes received and no node sent came from outside the cluster: the Costs page says how much at least, and on AWS what that costs a month if nodes reach the internet through a NAT gateway. The metrics do not say if there is one, or what came by a VPC endpoint instead, so it is in no total.

### Metrics

| Metric | From | For |
|---|---|---|
| `container_cpu_usage_seconds_total`, `container_memory_working_set_bytes` | kubelet (cAdvisor) | what pods really use |
| `container_network_transmit_bytes_total`, `container_network_receive_bytes_total` | kubelet (cAdvisor) | what pods send and get |
| `kubelet_volume_stats_used_bytes`, `kubelet_volume_stats_capacity_bytes` | kubelet | how full volumes are |
| `nginx_ingress_controller_response_size_sum` | ingress-nginx, with its metrics on | internet traffic of each Ingress |
| `envoy_cluster_upstream_cx_rx_bytes_total` | the proxies of Envoy Gateway | internet traffic of each HTTPRoute |
| `kube_node_info`, `kube_node_labels`, `kube_node_status_allocatable`, `kube_pod_info`, `kube_pod_status_phase`, `kube_pod_container_resource_requests` | kube-state-metrics | the days before the install |
| `DCGM_FI_DEV_GPU_UTIL`, `DCGM_FI_DEV_FB_USED` | DCGM exporter | how much GPUs work |

The first three rows are there with the usual kube-prometheus-stack. **Show Settings → Where the numbers come from** says which of them your Prometheus has and what to do about the others, and so does `GET /api/v1/sources`. A gateway that nobody scrapes looks the same as one without traffic.

## What is not in it

It is an estimate to compare namespaces, workloads and days, not the bill:

- discounts: Savings Plans, reserved instances, credits and prices agreed with the provider
- the control plane, NAT gateways (see [Traffic](#traffic)), snapshots, public IPv4 addresses and the capacity units (LCU) of load balancers
- traffic between zones, and internet traffic that no gateway above measures
- anything outside of the cluster, such as managed databases or buckets
- other clusters: each one has its own installation

Hours that were not recorded are left out and the page says how many there are: the real cost is then higher. Days are UTC.
