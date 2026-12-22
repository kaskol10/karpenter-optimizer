package api

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/recommender"
)

const (
	// savingsFresh is how long a sizing is reused: it reads every pod, and
	// prices every candidate type the first time.
	savingsFresh = 10 * time.Minute
	// savingsUsable is how old a sizing may be and still be shown while a new
	// one runs.
	savingsUsable  = time.Hour
	savingsTimeout = 3 * time.Minute
)

var errNoKarpenter = errors.New("Karpenter is not installed in this cluster") //nolint:staticcheck // shown to people

// savingsResult is the last sizing of every NodePool.
type savingsResult struct {
	recs []recommender.NodePoolCapacityRecommendation
	asOf time.Time // zero: never sized
	err  error     // why the last run failed
}

// savingsCache keeps one sizing for the Overview, the Recommendations page and
// anything else that asks, and never runs two at once.
type savingsCache struct {
	mu   sync.Mutex
	last savingsResult
	done chan struct{} // non-nil while a run is going; closed when it ends
}

// startSavings begins a sizing unless one is running or the last is fresh. It
// returns the running one's channel, or nil when there is nothing to wait for.
func (s *Server) startSavings(force bool) chan struct{} {
	c := &s.savings
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done != nil {
		return c.done
	}
	if !force && time.Since(c.last.asOf) < savingsFresh {
		return nil
	}
	done := make(chan struct{})
	c.done = done
	go func() {
		ctx, cancel := context.WithTimeout(s.rootCtx, savingsTimeout)
		defer cancel()
		recs, err := s.sizeNodePools(ctx)
		if err != nil {
			log.Printf("warning: sizing NodePools: %v", err)
		}
		c.mu.Lock()
		if err == nil {
			c.last = savingsResult{recs: recs, asOf: time.Now()}
		} else {
			c.last.err = err
		}
		c.done = nil
		c.mu.Unlock()
		close(done)
	}()
	return done
}

func (s *Server) sizeNodePools(ctx context.Context) ([]recommender.NodePoolCapacityRecommendation, error) {
	pools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		return nil, err
	}
	return s.recommender.SizeNodePools(ctx, pools)
}

// savingsNow returns the last sizing without waiting, and whether a newer one
// is on its way.
func (s *Server) savingsNow() (savingsResult, bool) {
	if s.k8sClient == nil || !s.hasKarpenter() {
		return savingsResult{err: errNoKarpenter}, false
	}
	running := s.startSavings(false) != nil
	s.savings.mu.Lock()
	defer s.savings.mu.Unlock()
	res := s.savings.last
	if time.Since(res.asOf) > savingsUsable {
		res.recs, res.asOf = nil, time.Time{}
	}
	return res, running
}

// savingsWait returns a fresh sizing, waiting for it if needed. With force it
// sizes again even when the last one is recent.
func (s *Server) savingsWait(ctx context.Context, force bool) (savingsResult, error) {
	if s.k8sClient == nil || !s.hasKarpenter() {
		return savingsResult{}, errNoKarpenter
	}
	if done := s.startSavings(force); done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return savingsResult{}, ctx.Err()
		}
	}
	s.savings.mu.Lock()
	defer s.savings.mu.Unlock()
	return s.savings.last, s.savings.last.err
}

// GetSavings godoc
// @Summary      What each NodePool could run on for less
// @Description  Every NodePool now and as recommended, with cost, risk, alternatives and the NodePool change to make. Sized at most every 10 minutes; refresh=true sizes again.
// @Tags         recommendations
// @Produce      json
// @Param        refresh  query     bool  false  "Size again instead of using the last result"
// @Success      200  {object}  map[string]interface{}  "NodePools and totals"
// @Failure      503  {object}  map[string]interface{}  "No cluster, or no Karpenter in it"
// @Failure      500  {object}  map[string]interface{}  "Internal server error"
// @Router       /savings [get]
func (s *Server) getSavings(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	if !s.karpenterRequired(c) {
		return
	}
	res, err := s.savingsWait(c.Request.Context(), c.Query("refresh") == "true")
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	var current, recommended float64
	costUnknown := false
	for _, rec := range res.recs {
		current += rec.CurrentCost
		recommended += rec.RecommendedCost
		costUnknown = costUnknown || rec.CurrentCostUnknown
	}
	c.JSON(200, gin.H{
		"nodePools": res.recs,
		"asOf":      res.asOf.UTC().Format(time.RFC3339),
		"cost": gin.H{
			"current":     current,
			"recommended": recommended,
			"savings":     current - recommended,
			"costUnknown": costUnknown,
			"currency":    awspricing.PricingCurrencyForRegion(s.config.AWSRegion),
		},
		"spotMarket": s.spotMarketInfo(),
	})
}
