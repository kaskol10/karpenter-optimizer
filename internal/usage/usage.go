// Package usage reads what pods and GPUs actually use, for display next to
// what they request (the Topology tab's hatched "requested but unused"
// capacity and its Usage lens).
//
// Two optional, read-only sources. Sizing also looks at them, to not size a
// pool below what its pods use, but must work without them:
//   - Prometheus (PROMETHEUS_URL): p95 over the last 24h per pod from cAdvisor
//     (container_cpu_usage_seconds_total, container_memory_working_set_bytes),
//     plus current GPU framebuffer use per card from the DCGM exporter
//     (DCGM_FI_DEV_FB_USED). A p95 over a day is what rightsizing needs.
//   - metrics-server (metrics.k8s.io): live CPU and memory per pod.
//
// The Collector tries them in order and caches the first that answers.
package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PodUsage is one pod's CPU and memory use.
type PodUsage struct {
	CPUCores  float64 `json:"cpuCores"`
	MemoryGiB float64 `json:"memoryGiB"`
}

// Snapshot is the usage of every pod (keyed "namespace/name") and GPU card
// (keyed by UUID, MiB in use) at one moment.
type Snapshot struct {
	Source string              `json:"source"` // "prometheus" or "metrics-server"
	Window string              `json:"window"` // "p95 over 24h" or "live"
	Pods   map[string]PodUsage `json:"-"`
	GPUs   map[string]float64  `json:"-"`
	// GPUBusy is, per node, the percentage of the last 24 hours (or of the part
	// it was there) that its GPUs were working. Prometheus with DCGM only.
	GPUBusy   map[string]float64 `json:"-"`
	FetchedAt time.Time          `json:"fetchedAt"`
}

// Provider fetches a Snapshot.
type Provider interface {
	Name() string
	Fetch(ctx context.Context) (*Snapshot, error)
}

// --- Prometheus ---------------------------------------------------------

// Queries the Prometheus provider runs. CPU and memory are the p95 of a 5m
// sampled series over 24h, summed over a pod's containers (container="" and
// "POD" are the pod-level and pause-container series, which double count).
const (
	promCPUQuery = `quantile_over_time(0.95, (sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{container!="",container!="POD"}[5m])))[24h:5m])`
	promMemQuery = `quantile_over_time(0.95, (sum by (namespace, pod) (container_memory_working_set_bytes{container!="",container!="POD"}))[24h:5m])`
	promGPUQuery = `max by (UUID) (DCGM_FI_DEV_FB_USED)`
	// The share of the day each card ran anything, averaged over the cards of a
	// node. Hostname is the node, also when the exporter restarts.
	promGPUBusyQuery = `avg by (Hostname) (sum by (Hostname, UUID) (sum_over_time(DCGM_FI_DEV_GPU_UTIL[24h])) / sum by (Hostname, UUID) (count_over_time(DCGM_FI_DEV_GPU_UTIL[24h])))`

	// What the kubelet of the node that mounts a volume reports, now.
	promVolumeUsedQuery = `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes)`
	promVolumeSizeQuery = `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_capacity_bytes)`
	// The same for some volumes, when they were last mounted in the last week. The
	// size takes every reading, so what it does not have was not mounted.
	promVolumeLastSizeQuery = `max by (namespace, persistentvolumeclaim) (last_over_time(kubelet_volume_stats_capacity_bytes%s[7d]))`
	promVolumeLastUsedQuery = `(max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes%s))[7d:10m]`
	// The last reading of each day (UTC) of the last week: a volume can be mounted
	// in working hours only, and have none at midnight.
	promVolumeDaysQuery = `(max by (namespace, persistentvolumeclaim) (last_over_time(kubelet_volume_stats_used_bytes[1d])))[7d:1d]`
)

// Prometheus reads usage from a Prometheus HTTP API.
type Prometheus struct {
	URL    string
	Client *http.Client
	// Tenant, when set, is sent as X-Scope-OrgID (Grafana Mimir, Cortex).
	Tenant string
	// at is the moment that queries are about; zero is now.
	at time.Time
}

// NewPrometheus returns a provider for the Prometheus at baseURL.
func NewPrometheus(baseURL string) *Prometheus {
	return &Prometheus{URL: strings.TrimRight(baseURL, "/"), Client: &http.Client{Timeout: 20 * time.Second}}
}

func (p *Prometheus) Name() string { return "prometheus" }

// Fetch runs the CPU and memory queries (both required) and the DCGM queries
// (optional: clusters without the exporter simply have no GPU usage).
func (p *Prometheus) Fetch(ctx context.Context) (*Snapshot, error) {
	slow := *p
	client := *p.Client
	client.Timeout = queryTimeout // a day of every pod takes a small Prometheus a while
	slow.Client = &client
	p = &slow
	cpu, err := p.query(ctx, promCPUQuery)
	if err != nil {
		return nil, err
	}
	mem, err := p.query(ctx, promMemQuery)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Source: "prometheus", Window: "p95 over 24h", Pods: map[string]PodUsage{}, GPUs: map[string]float64{}, GPUBusy: map[string]float64{}, FetchedAt: time.Now()}
	for _, s := range cpu {
		if key := podKeyFromLabels(s.Metric); key != "" {
			u := snap.Pods[key]
			u.CPUCores = s.Value
			snap.Pods[key] = u
		}
	}
	for _, s := range mem {
		if key := podKeyFromLabels(s.Metric); key != "" {
			u := snap.Pods[key]
			u.MemoryGiB = s.Value / (1 << 30)
			snap.Pods[key] = u
		}
	}
	if gpu, err := p.query(ctx, promGPUQuery); err == nil {
		for _, s := range gpu {
			if uuid := s.Metric["UUID"]; uuid != "" {
				snap.GPUs[uuid] = s.Value
			}
		}
	}
	if busy, err := p.query(ctx, promGPUBusyQuery); err == nil {
		for _, s := range busy {
			if node := s.Metric["Hostname"]; node != "" {
				snap.GPUBusy[node] = s.Value
			}
		}
	}
	return snap, nil
}

func podKeyFromLabels(m map[string]string) string {
	if m["namespace"] == "" || m["pod"] == "" {
		return ""
	}
	return m["namespace"] + "/" + m["pod"]
}

type promSample struct {
	Metric map[string]string
	Value  float64
}

// query runs an instant query and returns its vector result.
func (p *Prometheus) query(ctx context.Context, q string) ([]promSample, error) {
	var result []struct {
		Metric map[string]string `json:"metric"`
		Value  [2]any            `json:"value"`
	}
	if err := p.ask(ctx, q, "vector", &result); err != nil {
		return nil, err
	}
	out := make([]promSample, 0, len(result))
	for _, r := range result {
		if v, ok := promValue(r.Value); ok {
			out = append(out, promSample{Metric: r.Metric, Value: v})
		}
	}
	return out, nil
}

// promValue reads the value of a [time, "value"] pair.
func promValue(pair [2]any) (float64, bool) {
	s, ok := pair[1].(string)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsNaN(v)
}

// ask runs an instant query and decodes its result, which must be of type kind.
func (p *Prometheus) ask(ctx context.Context, q, kind string, result any) error {
	params := url.Values{"query": {q}}
	if !p.at.IsZero() {
		params.Set("time", strconv.FormatInt(p.at.Unix(), 10))
	}
	u := p.URL + "/api/v1/query?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if p.Tenant != "" {
		req.Header.Set("X-Scope-OrgID", p.Tenant)
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return fmt.Errorf("prometheus query: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("prometheus query: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&body); err != nil {
		return fmt.Errorf("prometheus query: decode: %w", err)
	}
	if body.Status != "success" {
		return fmt.Errorf("prometheus query: %s", body.Error)
	}
	if body.Data.ResultType != kind {
		return fmt.Errorf("prometheus query: unexpected result type %q", body.Data.ResultType)
	}
	if err := json.Unmarshal(body.Data.Result, result); err != nil {
		return fmt.Errorf("prometheus query: decode: %w", err)
	}
	return nil
}

// VolumeUsage is how full the file system of a volume is.
type VolumeUsage struct {
	UsedGiB float64
	SizeGiB float64 // of the file system, a little less than the disk
	// At is when it was read, only from LastVolumes: zero when that is not known
	// to some minutes.
	At time.Time
}

// Volumes reads how full each mounted volume is, keyed "namespace/claim". A
// volume that no pod mounts has no reading.
func (p *Prometheus) Volumes(ctx context.Context) (map[string]VolumeUsage, error) {
	used, err := p.query(ctx, promVolumeUsedQuery)
	if err != nil {
		return nil, err
	}
	sizes, err := p.query(ctx, promVolumeSizeQuery)
	if err != nil {
		return nil, err
	}
	key := func(s promSample) string { return s.Metric["namespace"] + "/" + s.Metric["persistentvolumeclaim"] }
	bySize := map[string]float64{}
	for _, s := range sizes {
		bySize[key(s)] = s.Value / (1 << 30)
	}
	out := map[string]VolumeUsage{}
	for _, s := range used {
		if size := bySize[key(s)]; size > 0 {
			out[key(s)] = VolumeUsage{UsedGiB: s.Value / (1 << 30), SizeGiB: size}
		}
	}
	return out, nil
}

// LastVolumes reads how full some volumes ("namespace/claim") were when a pod
// last had them mounted in the last week. What is not in the answer was not
// mounted, as far as Prometheus saw. Only for a few: a week of every volume takes
// a small Prometheus many seconds.
func (p *Prometheus) LastVolumes(ctx context.Context, claims []string) (map[string]VolumeUsage, error) {
	names, wanted := []string{}, map[string]bool{}
	for _, claim := range claims {
		_, name, _ := strings.Cut(claim, "/")
		names, wanted[claim] = append(names, regexp.QuoteMeta(name)), true
	}
	only := fmt.Sprintf("{persistentvolumeclaim=~%q}", strings.Join(names, "|"))
	sizes, err := p.query(ctx, fmt.Sprintf(promVolumeLastSizeQuery, only))
	if err != nil {
		return nil, err
	}
	out := map[string]VolumeUsage{}
	for _, s := range sizes {
		if key := s.Metric["namespace"] + "/" + s.Metric["persistentvolumeclaim"]; wanted[key] {
			out[key] = VolumeUsage{SizeGiB: s.Value / (1 << 30)}
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	var result []struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	if err := p.ask(ctx, fmt.Sprintf(promVolumeLastUsedQuery, only), "matrix", &result); err != nil {
		return nil, err
	}
	for _, r := range result {
		key := r.Metric["namespace"] + "/" + r.Metric["persistentvolumeclaim"]
		u, seen := out[key]
		for _, pair := range r.Values {
			if at, timed := pair[0].(float64); timed {
				if v, ok := promValue(pair); ok {
					u.UsedGiB, u.At = v/(1<<30), time.Unix(int64(at), 0)
				}
			}
		}
		if seen {
			out[key] = u
		}
	}
	return out, nil
}

// VolumeDays reads how much each mounted volume held at the end of the days
// (UTC) of the last week, in GiB and the oldest first, keyed "namespace/claim".
// A day between two others in which nothing mounted it gets a value between
// theirs, so that what is one day apart in the list was one day apart.
func (p *Prometheus) VolumeDays(ctx context.Context) (map[string][]float64, error) {
	var result []struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	if err := p.ask(ctx, promVolumeDaysQuery, "matrix", &result); err != nil {
		return nil, err
	}
	out := map[string][]float64{}
	for _, r := range result {
		key := r.Metric["namespace"] + "/" + r.Metric["persistentvolumeclaim"]
		var last float64 // when the value before was read
		for _, pair := range r.Values {
			at, timed := pair[0].(float64)
			v, ok := promValue(pair)
			if !ok || !timed {
				continue
			}
			v /= 1 << 30
			if days := out[key]; len(days) > 0 {
				from, gap := days[len(days)-1], int(math.Round((at-last)/86400))
				for i := 1; i < gap; i++ {
					out[key] = append(out[key], from+(v-from)*float64(i)/float64(gap))
				}
			}
			out[key], last = append(out[key], v), at
		}
	}
	return out, nil
}

// What a Prometheus says about itself: how much it may keep, and since when it
// has data. It deletes whole blocks, the oldest first.
const (
	promKeepsTimeQuery  = `max by (namespace, pod) (prometheus_tsdb_retention_limit_seconds)`
	promKeepsBytesQuery = `max by (namespace, pod) (prometheus_tsdb_retention_limit_bytes)`
	promOldestQuery     = `max by (namespace, pod) (time() - prometheus_tsdb_lowest_timestamp_seconds)`
)

// Retention is how much a Prometheus keeps, and how much of it is there.
type Retention struct {
	Days float64 // 0 is not known, or no limit
	GiB  float64 // the same
	Has  float64 // days of data
}

// Retentions reads the limits of each Prometheus that is scraped, keyed
// "namespace/pod". Older versions do not say their time.
func (p *Prometheus) Retentions(ctx context.Context) (map[string]Retention, error) {
	out := map[string]Retention{}
	for _, q := range []struct {
		query string
		set   func(*Retention, float64)
	}{
		{promKeepsTimeQuery, func(r *Retention, v float64) { r.Days = v / 86400 }},
		{promKeepsBytesQuery, func(r *Retention, v float64) { r.GiB = v / (1 << 30) }},
		{promOldestQuery, func(r *Retention, v float64) { r.Has = v / 86400 }},
	} {
		samples, err := p.query(ctx, q.query)
		if err != nil {
			return nil, err
		}
		for _, s := range samples {
			if key := podKeyFromLabels(s.Metric); key != "" {
				r := out[key]
				q.set(&r, s.Value)
				out[key] = r
			}
		}
	}
	return out, nil
}

// --- metrics-server -----------------------------------------------------

// MetricsServerPath is the metrics.k8s.io pod metrics list for all namespaces.
const MetricsServerPath = "/apis/metrics.k8s.io/v1beta1/pods"

// MetricsServer reads live pod usage from metrics.k8s.io through a raw GET
// (the Kubernetes client's REST client), so no metrics client dependency is
// needed.
type MetricsServer struct {
	Get func(ctx context.Context, absPath string) ([]byte, error)
}

func (m *MetricsServer) Name() string { return "metrics-server" }

// Fetch lists pod metrics and sums each pod's containers.
func (m *MetricsServer) Fetch(ctx context.Context) (*Snapshot, error) {
	raw, err := m.Get(ctx, MetricsServerPath)
	if err != nil {
		return nil, fmt.Errorf("metrics-server: %w", err)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Containers []struct {
				Usage map[string]string `json:"usage"`
			} `json:"containers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("metrics-server: decode: %w", err)
	}
	snap := &Snapshot{Source: "metrics-server", Window: "live", Pods: map[string]PodUsage{}, GPUs: map[string]float64{}, FetchedAt: time.Now()}
	for _, item := range list.Items {
		var u PodUsage
		for _, c := range item.Containers {
			if cpu, err := ParseQuantity(c.Usage["cpu"]); err == nil {
				u.CPUCores += cpu
			}
			if mem, err := ParseQuantity(c.Usage["memory"]); err == nil {
				u.MemoryGiB += mem / (1 << 30)
			}
		}
		snap.Pods[item.Metadata.Namespace+"/"+item.Metadata.Name] = u
	}
	return snap, nil
}

// ParseQuantity reads the Kubernetes quantity forms metrics-server returns:
// a plain number, a decimal suffix (n, u, m, k, M, G, T) or a binary suffix
// (Ki, Mi, Gi, Ti). CPU comes back in cores, memory in bytes.
func ParseQuantity(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty quantity")
	}
	suffixes := []struct {
		suffix string
		factor float64
	}{
		{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40},
		{"n", 1e-9}, {"u", 1e-6}, {"m", 1e-3}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12},
	}
	for _, sf := range suffixes {
		if strings.HasSuffix(s, sf.suffix) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, sf.suffix), 64)
			if err != nil {
				return 0, fmt.Errorf("bad quantity %q", s)
			}
			return v * sf.factor, nil
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("bad quantity %q", s)
	}
	return v, nil
}

// --- Collector ----------------------------------------------------------

const (
	// windowTTL is how long usage over a day is kept: it hardly moves in ten
	// minutes, and working it out is the heaviest query Prometheus gets here.
	windowTTL = 10 * time.Minute
	// windowKeep is how long it is still better than nothing, or than a live
	// reading, when Prometheus does not answer.
	windowKeep = time.Hour
	// fetchTimeout is per provider, so a slow one leaves time for the next.
	fetchTimeout = 90 * time.Second
	queryTimeout = time.Minute
)

// Collector asks its providers in order and caches the first answer, so a busy
// Topology tab does not hammer Prometheus or the API server. The question goes
// on when a caller stops waiting: a slow Prometheus answers the next one. With
// no provider answering it caches the miss too, and logs each provider's first
// failure once.
type Collector struct {
	providers []Provider
	ttl       time.Duration // of a live reading and of a miss

	mu      sync.Mutex
	last    *Snapshot
	lastAt  time.Time     // when last was read
	at      time.Time     // of the last try
	running chan struct{} // closed when the fetch under way ends; nil without one
	logged  map[string]bool
	nowFunc func() time.Time
}

// NewCollector returns a Collector over providers (in preference order).
func NewCollector(ttl time.Duration, providers ...Provider) *Collector {
	return &Collector{providers: providers, ttl: ttl, logged: map[string]bool{}, nowFunc: time.Now}
}

// overWindow is true for usage over a day, false for a live reading.
func overWindow(s *Snapshot) bool { return s != nil && s.Source == "prometheus" }

// Get returns the cached snapshot. An old one is read again: usage over a day
// is returned meanwhile, for a live reading or none it waits until ctx is
// done. nil means no source is available, or not yet; Snapshot.FetchedAt says
// how old an answer is.
func (c *Collector) Get(ctx context.Context) *Snapshot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	now := c.nowFunc()
	ttl := c.ttl
	if overWindow(c.last) && c.lastAt.Equal(c.at) {
		ttl = max(windowTTL, c.ttl)
	}
	if c.running == nil {
		if !c.at.IsZero() && now.Sub(c.at) < ttl {
			defer c.mu.Unlock()
			return c.last
		}
		c.running = make(chan struct{})
		// The answer is shared, so one caller going away must not cut it short.
		go c.fetch(context.WithoutCancel(ctx), now, c.running)
	}
	running := c.running
	if overWindow(c.last) && now.Sub(c.lastAt) < windowKeep {
		defer c.mu.Unlock()
		return c.last
	}
	c.mu.Unlock()
	select {
	case <-running:
	case <-ctx.Done():
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// Running is true while a reading is under way, so what is missing now is on
// its way.
func (c *Collector) Running() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running != nil
}

func (c *Collector) fetch(ctx context.Context, now time.Time, done chan struct{}) {
	var got *Snapshot
	for _, p := range c.providers {
		one, cancel := context.WithTimeout(ctx, fetchTimeout)
		snap, err := p.Fetch(one)
		cancel()
		if err == nil {
			got = snap
			break
		}
		c.mu.Lock()
		if !c.logged[p.Name()] {
			log.Printf("usage: %s unavailable: %v (the Usage lens hides without a source)", p.Name(), err)
			c.logged[p.Name()] = true
		}
		// Usage over a day is worth more than what the next source sees now.
		keep := overWindow(c.last) && now.Sub(c.lastAt) < windowKeep
		c.mu.Unlock()
		if keep {
			break
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = now
	if got != nil {
		c.last, c.lastAt = got, now
	} else if !overWindow(c.last) || now.Sub(c.lastAt) >= windowKeep {
		c.last = nil
	}
	c.running = nil
	close(done)
}
