package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/usage"
)

const (
	sourcesTTL     = 10 * time.Minute
	sourcesRetry   = 30 * time.Second // somebody may be setting it up
	sourcesTimeout = 30 * time.Second
)

// States of a source.
const (
	sourceFound   = "found"
	sourceMissing = "missing"
	sourceUnused  = "not-found" // missing, which is right unless the cluster has what it is about
	sourceUnknown = "unknown"   // Prometheus did not answer
)

// SourcesReport says where the numbers come from, and which are missing.
type SourcesReport struct {
	// Prometheus is "connected", "not-answering" or "not-configured".
	Prometheus string `json:"prometheus"`
	// Error is what Prometheus, or the way to it, said.
	Error string `json:"error,omitempty"`
	// HistoryDurable is false when a restart loses the recorded costs.
	HistoryDurable bool     `json:"historyDurable"`
	Sources        []Source `json:"sources"`
}

// Source is metrics that Prometheus has or should have.
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// From is what has to be scraped.
	From  string `json:"from"`
	State string `json:"state"`
	// Missing is the metrics that are not there.
	Missing []string `json:"missing,omitempty"`
	// Hint is what to do about it.
	Hint string `json:"hint,omitempty"`
}

// sourceTexts has the needs of the usage package in the order they are shown.
var sourceTexts = []struct {
	id, name, from, hint string
	optional             bool // only for who has it
}{
	{"use", "What pods really use", "kubelet (cAdvisor)", "Scrape /metrics/cadvisor of the kubelet. Without it, requests cannot be compared with use.", false},
	{"volumes", "How full volumes are", "kubelet", "Scrape /metrics of the kubelet. Without it, volumes only have a size and a price. Some storage drivers report nothing.", false},
	{"network", "What pods send and get", "kubelet (cAdvisor)", "Scrape /metrics/cadvisor of the kubelet, with its container_network metrics.", false},
	{"past", "The days before the install", "kube-state-metrics", "Scrape kube-state-metrics. Without it, costs start on the day of the install.", false},
	{"node-labels", "The type of nodes that are gone", "kube-state-metrics, with the labels of nodes", "Set metricLabelsAllowlist of kube-state-metrics to nodes=[*]. It counts from then on. Without it, a day before the install is only filled if all of its nodes are still there.", false},
	{"envoy", "Internet traffic by HTTPRoute", "the proxies of Envoy Gateway", "Only if you use Envoy Gateway: scrape its proxies. A gateway that nobody asked anything looks the same.", true},
	{"nginx", "Internet traffic by Ingress", "ingress-nginx", "Only if you use ingress-nginx: turn its metrics on and scrape them. A controller that nobody asked anything looks the same.", true},
	{"gpus", "How much GPUs work", "DCGM exporter", "Only if you have GPU nodes: run the DCGM exporter and scrape it. With nodes that come and go, it is missing while none is there.", true},
}

type metricFinder interface {
	Missing(context.Context) (map[string][]string, error)
}

type sourcesCache struct {
	mu   sync.Mutex
	last *SourcesReport
	till time.Time
}

// getSources godoc
// @Summary      Where the numbers come from
// @Description  If Prometheus answers, which of the metrics that the costs, the use and the traffic are read from it has, and what to do about the ones that are missing.
// @Tags         health
// @Produce      json
// @Success      200  {object}  SourcesReport
// @Router       /sources [get]
func (s *Server) getSources(c *gin.Context) {
	c.JSON(200, s.sourcesReport(c.Request.Context()))
}

func (s *Server) sourcesReport(ctx context.Context) *SourcesReport {
	c := &s.sources
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Now().Before(c.till) {
		return c.last
	}
	var missing map[string][]string
	var err error
	if s.metrics != nil {
		// The result is shared, so one caller going away must not cut it short.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sourcesTimeout)
		defer cancel()
		missing, err = s.metrics.Missing(ctx)
	}
	report := buildSources(s.metrics != nil, missing, err)
	report.HistoryDurable = s.costHistoryDurable
	c.last, c.till = report, time.Now().Add(sourcesTTL)
	for _, source := range report.Sources {
		if source.State == sourceMissing || source.State == sourceUnknown {
			c.till = time.Now().Add(sourcesRetry)
		}
	}
	return report
}

func buildSources(configured bool, missing map[string][]string, err error) *SourcesReport {
	report := &SourcesReport{Prometheus: "connected", Sources: []Source{}}
	switch {
	case !configured:
		report.Prometheus = "not-configured"
	case err != nil:
		report.Prometheus, report.Error = "not-answering", err.Error()
	}
	for _, t := range sourceTexts {
		source := Source{ID: t.id, Name: t.name, From: t.from, State: sourceFound}
		switch gone := missing[t.id]; {
		case report.Prometheus != "connected":
			source.State = sourceUnknown
		case len(gone) > 0:
			source.State, source.Hint = sourceMissing, t.hint
			if t.optional {
				source.State = sourceUnused
			}
			for _, series := range gone {
				name, _, _ := strings.Cut(series, "{")
				source.Missing = append(source.Missing, name)
			}
		}
		report.Sources = append(report.Sources, source)
	}
	return report
}

var _ metricFinder = (*usage.Prometheus)(nil)
