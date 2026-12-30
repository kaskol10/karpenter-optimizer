package api

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func TestKeepSizedNeedsNoVisitor(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = true
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	var runs atomic.Int32
	s.savings.size = func(context.Context) ([]recommender.NodePoolCapacityRecommendation, error) {
		if runs.Add(1) == 1 {
			return nil, errors.New("the API server is away")
		}
		return []recommender.NodePoolCapacityRecommendation{{NodePoolName: "a"}}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		s.keepSized(ctx, 5*time.Millisecond)
		close(stopped)
	}()
	eventually(t, "a sizing after a failed one", func() bool {
		s.savings.mu.Lock()
		defer s.savings.mu.Unlock()
		return !s.savings.last.asOf.IsZero()
	})
	res, running := s.savingsNow()
	if running || len(res.recs) != 1 || res.err != nil {
		t.Errorf("the first visitor got %+v, running %v", res, running)
	}
	// A fresh sizing is left alone.
	time.Sleep(30 * time.Millisecond)
	if n := runs.Load(); n != 2 {
		t.Errorf("sized %d times, want 2", n)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("it goes on after the server closed")
	}
}

func TestKeepSizedWithoutKarpenter(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	s.savings.size = func(context.Context) ([]recommender.NodePoolCapacityRecommendation, error) {
		t.Error("sized without Karpenter")
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	s.keepSized(ctx, 5*time.Millisecond)
}

// A sizing that compared only a few types, since the list was still being
// downloaded, is shown as not finished and is not reused for long.
func TestSavingsBeforeTheInstanceTypesAreThere(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = true
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	var runs atomic.Int32
	s.savings.size = func(context.Context) ([]recommender.NodePoolCapacityRecommendation, error) {
		runs.Add(1)
		return []recommender.NodePoolCapacityRecommendation{{NodePoolName: "a"}}, nil
	}
	s.savings.last = savingsResult{asOf: time.Now(), recs: []recommender.NodePoolCapacityRecommendation{{NodePoolName: "a", FewTypes: recommender.TypesLoading}}}
	res, running := s.savingsNow()
	if running || !res.tooEarly() {
		t.Fatalf("at once: %+v, running %v", res, running)
	}
	text, err := savingsText(res, "", "$", noLink)
	if err != nil || !strings.Contains(text, "No clearly cheaper nodes yet") {
		t.Errorf("text = %q, %v", text, err)
	}
	s.savings.last.asOf = time.Now().Add(-savingsAgain)
	res, err = s.savingsWait(context.Background(), false)
	if err != nil || res.tooEarly() || runs.Load() != 1 {
		t.Errorf("a minute later: %+v, %v, %d runs", res, err, runs.Load())
	}
	s.savings.last.asOf = time.Now().Add(-savingsAgain)
	if _, running := s.savingsNow(); running {
		t.Error("a complete sizing is reused for longer")
	}
}
