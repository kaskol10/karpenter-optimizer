package api

import (
	"context"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/llmhealth"
)

const servingCacheTTL = 15 * time.Second

var (
	servingProber    = llmhealth.NewProber()
	servingCacheMu   sync.Mutex
	servingCacheLast time.Time
	servingCachePods []llmhealth.PodHealth
)

// getServing lists LLM serving pods (vLLM/sglang) and probes each for
// inference health. Results are cached for 15s to bound probe load. models is
// what each did in the last 7 days and what a token cost (Prometheus), and
// waiting the servers that do not run yet. stopped is what the models that no
// server serves now did in those days.
func (s *Server) getServing(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	health, err := s.servingHealth(ctx)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	models, loading := s.modelUsage(health)
	// Without it the page still has everything about the servers that run.
	waiting, _ := s.k8sClient.WaitingLLMPods(ctx)
	stopped, later := s.stoppedModels(health, waiting)
	c.JSON(200, gin.H{"pods": health, "models": models, "modelsLoading": loading || later, "waiting": waiting, "stopped": stopped})
}

// servingHealth probes the LLM serving pods with everything the Serving page
// shows, or returns the last result while it is recent.
func (s *Server) servingHealth(ctx context.Context) ([]llmhealth.PodHealth, error) {
	if pods, ok := servingCache(); ok {
		return pods, nil
	}
	health, err := s.probeServingPods(ctx)
	if err != nil {
		return nil, err
	}
	// The history sampler skips neighbours, cost and hosted prices.
	s.attachGPUNeighbours(ctx, health)
	s.attachServingCost(ctx, health)
	if len(health) > 0 {
		s.startHostedPrices()
	}
	attachHostedPrices(health, s.hostedPrices)
	storeServingCache(health)
	return health, nil
}

// probeServingPods discovers LLM serving pods, probes each one, and enriches
// the result with node placement (instance type, GPU model/count). Shared by
// the on-demand endpoint and the serving history sampler.
func (s *Server) probeServingPods(ctx context.Context) ([]llmhealth.PodHealth, error) {
	pods, err := s.k8sClient.FindLLMPods(ctx)
	if err != nil {
		return nil, err
	}

	// Side by side: a server that does not answer takes its full timeouts, and
	// must not hold up the others.
	probed := make([]llmhealth.PodHealth, len(pods))
	var wg sync.WaitGroup
	for i, p := range pods {
		wg.Go(func() { probed[i] = servingProber.Probe(ctx, p.Namespace, p.Name, p.IP, p.Port) })
	}
	wg.Wait()

	var health []llmhealth.PodHealth
	for i, p := range pods {
		h := probed[i]
		h.Node = p.NodeName
		h.GPURequested = p.GPURequested
		if !h.Online {
			h.KubernetesReady = p.Ready
			if !p.StartingSince.IsZero() {
				h.StartingSince = p.StartingSince.UTC().Format(time.RFC3339)
			}
		}
		// Surface the physical GPU cards (HAMi/KAI annotation) so the UI can
		// show which specific card(s) each model occupies.
		if len(p.GPUDevices) > 0 {
			devices := make([]llmhealth.GPUDevice, len(p.GPUDevices))
			for j, d := range p.GPUDevices {
				devices[j] = llmhealth.GPUDevice{UUID: d.UUID, Model: d.Model, MemoryMiB: d.MemoryMiB, Index: d.Index}
			}
			h.GPUDevices = devices
		}
		health = append(health, h)
	}

	if len(health) > 0 {
		nodeNames := make([]string, 0, len(health))
		seen := make(map[string]bool, len(health))
		for _, h := range health {
			if h.Node != "" && !seen[h.Node] {
				seen[h.Node] = true
				nodeNames = append(nodeNames, h.Node)
			}
		}
		if placements, perr := s.k8sClient.GetNodePlacement(ctx, nodeNames); perr == nil {
			for i := range health {
				if p, ok := placements[health[i].Node]; ok {
					health[i].NodeHostname = p.Hostname
					health[i].NodeInstanceType = p.InstanceType
					health[i].GPUModel = p.GPUModel
					health[i].GPUCapacity = p.GPUCapacity
					health[i].NodeCapacityType = p.CapacityType
					health[i].NodeGPUMemMiB = p.GPUMemTotalMiB
				}
			}
		}
	}
	return health, nil
}

func servingCache() ([]llmhealth.PodHealth, bool) {
	servingCacheMu.Lock()
	defer servingCacheMu.Unlock()
	if time.Since(servingCacheLast) < servingCacheTTL && servingCachePods != nil {
		return servingCachePods, true
	}
	return nil, false
}

func storeServingCache(pods []llmhealth.PodHealth) {
	servingCacheMu.Lock()
	defer servingCacheMu.Unlock()
	servingCacheLast = time.Now()
	servingCachePods = pods
}
