package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var k kept[int]
		refreshes := 0
		finish := make(chan bool) // whether the refresh has an answer
		ask := func() *int {
			return k.old(time.Now(), time.Minute, func() {
				refreshes++
				if <-finish {
					v := 2
					k.set(&v, time.Now())
				}
			})
		}
		if ask() != nil {
			t.Fatal("an answer before there was one")
		}
		one := 1
		k.set(&one, time.Now())
		if ask() != nil {
			t.Error("a fresh answer needs no refresh")
		}

		time.Sleep(10 * time.Minute)
		for range 3 {
			if got := ask(); got == nil || *got != 1 {
				t.Fatalf("while it is refreshed: %v", got)
			}
			synctest.Wait()
		}
		if refreshes != 1 {
			t.Errorf("%d refreshes at the same time", refreshes)
		}
		finish <- true
		synctest.Wait()
		if ask() != nil {
			t.Error("the new answer is fresh")
		}

		time.Sleep(2 * time.Minute)
		if got := ask(); got == nil || *got != 2 {
			t.Errorf("the next time: %v", got)
		}
		finish <- false
		synctest.Wait()
		if ask() != nil {
			t.Error("the refresh had no answer: the caller has to say why")
		}

		k.set(&one, time.Now())
		time.Sleep(keptFor + time.Minute)
		if ask() != nil {
			t.Error("too old to show")
		}
	})
}

func TestLastAnswerFirst(t *testing.T) {
	s := setupTestServer()
	defer s.Close()
	s.karpenterDetected = false
	s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
	then := time.Now().Add(-20 * time.Minute)
	stamp := then.UTC().Format(time.RFC3339)
	s.costs.kept.set(&CostReport{CheckedAt: stamp}, then)
	s.attention.kept.set(&AttentionReport{CheckedAt: stamp}, then)
	for _, path := range []string{"costs", "attention"} {
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/"+path, nil))
		var got struct {
			CheckedAt  string
			Refreshing bool
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Refreshing || got.CheckedAt != stamp {
			t.Errorf("%s: %d %+v, want the last one and that it is refreshed", path, w.Code, got)
		}
	}
	s.costs.kept.mu.Lock()
	defer s.costs.kept.mu.Unlock()
	if s.costs.kept.value.Refreshing {
		t.Error("the kept answer itself was changed")
	}
}
