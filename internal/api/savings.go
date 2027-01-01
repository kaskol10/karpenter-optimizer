package api

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/recommender"
)

const (
	// savingsFresh is how long a sizing is reused: it reads every pod, and
	// prices every candidate type the first time.
	savingsFresh = 10 * time.Minute
	// savingsUsable is how old a sizing may be and still be shown while a new
	// one runs.
	savingsUsable = time.Hour
	// savingsEvery is how often it sizes when nobody asks: twice within
	// savingsUsable, so one failed run leaves no gap.
	savingsEvery   = 25 * time.Minute
	savingsTimeout = 3 * time.Minute
	// savingsAgain is when to size again after a run that did not wait for the
	// list of instance types: it compared only a few.
	savingsAgain = time.Minute
)

var errNoKarpenter = errors.New("Karpenter is not installed in this cluster") //nolint:staticcheck // shown to people

// savingsResult is the last sizing of every NodePool.
type savingsResult struct {
	recs []recommender.NodePoolCapacityRecommendation
	// fitted is the same with requests that fit what was used; nil when that is
	// not known. fitLater says that the days of use were still being read.
	fitted   []recommender.NodePoolCapacityRecommendation
	fitLater bool
	fitSince string    // the first reading behind fitted
	asOf     time.Time // zero: never sized
	err      error     // why the last run failed
}

// tooEarly is true when the list of instance types was still being downloaded,
// so that "cheaper nodes" is not known yet.
func (r savingsResult) tooEarly() bool {
	return slices.ContainsFunc(r.recs, func(rec recommender.NodePoolCapacityRecommendation) bool {
		return rec.FewTypes == recommender.TypesLoading
	})
}

// savingsCache keeps one sizing for the Overview, the Recommendations page and
// anything else that asks, and never runs two at once.
type savingsCache struct {
	mu   sync.Mutex
	last savingsResult
	done chan struct{} // non-nil while a run is going; closed when it ends
	// size replaces sizeNodePools in tests.
	size func(context.Context) (savingsResult, error)
}

// keepSized sizes the NodePools now and then, so the first visitor in hours
// does not find "cheaper nodes" still being worked out. It returns when ctx is
// cancelled.
func (s *Server) keepSized(ctx context.Context, every time.Duration) {
	for ctx.Err() == nil {
		next := every
		// Asked each time: Karpenter can be installed later.
		if s.hasKarpenter() {
			if done := s.startSavings(false); done != nil {
				select {
				case <-ctx.Done():
					return
				case <-done:
				}
			}
			s.savings.mu.Lock()
			if s.savings.last.tooEarly() || s.savings.last.fitLater {
				next = min(next, savingsAgain)
			}
			s.savings.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(next):
		}
	}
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
	fresh := savingsFresh
	if c.last.tooEarly() || c.last.fitLater {
		fresh = savingsAgain
	}
	if !force && time.Since(c.last.asOf) < fresh {
		return nil
	}
	done := make(chan struct{})
	c.done = done
	size := c.size
	if size == nil {
		size = s.sizeNodePools
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.rootCtx, savingsTimeout)
		defer cancel()
		res, err := size(ctx)
		if err != nil {
			log.Printf("warning: sizing NodePools: %v", err)
		}
		c.mu.Lock()
		if err == nil {
			res.asOf = time.Now()
			c.last = res
		} else {
			c.last.err = err
		}
		c.done = nil
		c.mu.Unlock()
		close(done)
	}()
	return done
}

func (s *Server) sizeNodePools(ctx context.Context) (savingsResult, error) {
	pools, err := s.k8sClient.ListNodePools(ctx)
	if err != nil {
		return savingsResult{}, err
	}
	var res savingsResult
	if res.recs, err = s.recommender.SizeNodePools(ctx, pools); err != nil {
		return savingsResult{}, err
	}
	averages := s.poolAverages(newPools(pools, time.Now()), time.Now())
	setAverages(res.recs, averages)
	fits, err := s.fitReport(ctx)
	switch {
	case err != nil || fits.Days == 0 && !fits.Loading:
	case fits.Loading:
		res.fitLater = true
	default:
		if res.fitted, err = s.recommender.SizeNodePools(ctx, fittedPools(pools, fits.onNode)); err != nil {
			log.Printf("warning: sizing NodePools with requests that fit: %v", err)
		}
		setAverages(res.fitted, averages)
		res.fitSince = fits.Since
	}
	return res, nil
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
		res.recs, res.fitted, res.asOf = nil, nil, time.Time{}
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
// @Description  Every NodePool now and as recommended, with cost, risk, alternatives and the NodePool change to make. Sized in the background, and at most every 10 minutes when asked; refresh=true sizes again.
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
			"currency":    recommender.Currency(s.config),
		},
		"spotMarket": s.spotMarketInfo(),
	})
}
