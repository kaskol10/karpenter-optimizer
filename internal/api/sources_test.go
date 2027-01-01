package api

import (
	"context"
	"errors"
	"testing"

	"github.com/karpenter-optimizer/internal/usage"
)

type fakeFinder struct {
	missing map[string][]string
	err     error
	calls   int
}

func (f *fakeFinder) Missing(context.Context) (map[string][]string, error) {
	f.calls++
	return f.missing, f.err
}

func sourceByID(t *testing.T, r *SourcesReport, id string) Source {
	t.Helper()
	for _, s := range r.Sources {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no source %q", id)
	return Source{}
}

func TestSources(t *testing.T) {
	finder := &fakeFinder{missing: map[string][]string{
		"node-labels": {`kube_node_labels{label_node_kubernetes_io_instance_type!=""}`},
		"gpus":        {"DCGM_FI_DEV_GPU_UTIL"},
	}}
	s := &Server{metrics: finder, costHistoryDurable: true}
	r := s.sourcesReport(context.Background())
	if r.Prometheus != "connected" || !r.HistoryDurable {
		t.Fatalf("report = %+v", r)
	}
	if got := sourceByID(t, r, "use"); got.State != sourceFound || got.Hint != "" {
		t.Errorf("use = %+v", got)
	}
	if got := sourceByID(t, r, "node-labels"); got.State != sourceMissing || got.Hint == "" || len(got.Missing) != 1 || got.Missing[0] != "kube_node_labels" {
		t.Errorf("node-labels = %+v", got)
	}
	if got := sourceByID(t, r, "gpus"); got.State != sourceUnused {
		t.Errorf("a cluster may have no GPUs: %+v", got)
	}
	s.sourcesReport(context.Background())
	if finder.calls != 1 {
		t.Errorf("asked %d times, want 1", finder.calls)
	}
}

func TestSourcesWithoutPrometheus(t *testing.T) {
	r := (&Server{}).sourcesReport(context.Background())
	if r.Prometheus != "not-configured" || sourceByID(t, r, "use").State != sourceUnknown {
		t.Errorf("report = %+v", r)
	}
	r = (&Server{metrics: &fakeFinder{err: errors.New("HTTP 503")}}).sourcesReport(context.Background())
	if r.Prometheus != "not-answering" || r.Error != "HTTP 503" || sourceByID(t, r, "use").State != sourceUnknown {
		t.Errorf("report = %+v", r)
	}
}

// Every need is shown, and nothing that is never asked for.
func TestSourceTextsAreTheNeeds(t *testing.T) {
	shown := map[string]bool{}
	for _, text := range sourceTexts {
		shown[text.id] = true
	}
	for _, need := range usage.Needs {
		if !shown[need.ID] {
			t.Errorf("%q has no text", need.ID)
		}
	}
	if len(shown) != len(usage.Needs) {
		t.Errorf("%d texts for %d needs", len(shown), len(usage.Needs))
	}
}
