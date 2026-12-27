package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/awspricing"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	storageCacheTTL = time.Minute
	storageTimeout  = 30 * time.Second
	// storagePriceWait is how long the list waits for prices: they come with a
	// download of minutes, and the volumes are worth showing without them.
	storagePriceWait = 3 * time.Second
	// volumeFullPct is from when a volume counts as almost full.
	volumeFullPct = 85.0
)

// StorageVolume is a volume with what it costs and how full it is.
type StorageVolume struct {
	kubernetes.Volume
	// UsedGiB and UsedPercent are measured, now; nil when nothing measured
	// them, as for a volume no pod mounts.
	UsedGiB     *float64 `json:"usedGiB,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	// CostPerMonth is the list price of its size; nil when not known.
	CostPerMonth *float64 `json:"costPerMonth,omitempty"`
}

// StorageSummary adds the volumes up.
type StorageSummary struct {
	Volumes      int     `json:"volumes"` // that have a disk
	SizeGiB      float64 `json:"sizeGiB"`
	CostPerMonth float64 `json:"costPerMonth"` // of the volumes with a price
	Unpriced     int     `json:"unpriced"`
	// Unused is what no pod mounts: claims without a pod and volumes whose
	// claim is gone.
	Unused             int     `json:"unused"`
	UnusedGiB          float64 `json:"unusedGiB"`
	UnusedCostPerMonth float64 `json:"unusedCostPerMonth"`
	// Measured covers the volumes with a reading; the figures below are only
	// about them.
	Measured          int     `json:"measured"`
	MeasuredGiB       float64 `json:"measuredGiB"`
	UsedGiB           float64 `json:"usedGiB"`
	EmptyCostPerMonth float64 `json:"emptyCostPerMonth"` // share of the price that pays for free space
}

// StorageReport is the volumes of the cluster and what is not known about them.
type StorageReport struct {
	Volumes  []StorageVolume `json:"volumes"`
	Summary  StorageSummary  `json:"summary"`
	Currency string          `json:"currency"`
	// Notes say what is missing and why, for people.
	Notes []string `json:"notes"`
	// PricesLoading is true while the price list is being downloaded.
	PricesLoading bool   `json:"pricesLoading"`
	CheckedAt     string `json:"checkedAt"`
}

type storageCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	last *StorageReport
}

type volumeReader interface {
	Volumes(context.Context) (map[string]usage.VolumeUsage, error)
}

// getStorage godoc
// @Summary      Volumes, their cost and use
// @Description  Every PersistentVolumeClaim, and every volume whose claim is gone, with its list price per month (EBS), how full it is (kubelet metrics from Prometheus) and the workloads that mount it.
// @Tags         cluster
// @Produce      json
// @Success      200  {object}  StorageReport
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /storage [get]
func (s *Server) getStorage(c *gin.Context) {
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	report, err := s.storageReport(c.Request.Context())
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, report)
}

func (s *Server) storageReport(ctx context.Context) (*StorageReport, error) {
	c := &s.storage
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.at) < storageCacheTTL {
		return c.last, nil
	}
	// The result is shared, so one caller going away must not cut it short.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storageTimeout)
	defer cancel()

	list, err := s.k8sClient.ListVolumes(ctx)
	if err != nil {
		return nil, err
	}
	var notes []string
	if list.ReleasedHidden {
		notes = append(notes, "Volumes whose claim is gone cannot be listed: the service account may not read PersistentVolumes. Update the Helm chart, or its ClusterRole.")
	}
	if list.TypesHidden {
		notes = append(notes, "Volumes have no price: the service account may not read StorageClasses, which say their type. Update the Helm chart, or its ClusterRole.")
	}

	var used map[string]usage.VolumeUsage
	switch {
	case s.volumeUsage == nil:
		notes = append(notes, "How full the volumes are is not known: it needs Prometheus (PROMETHEUS_URL).")
	default:
		if used, err = s.volumeUsage.Volumes(ctx); err != nil {
			notes = append(notes, "How full the volumes are could not be read: "+err.Error())
		} else if len(used) == 0 {
			notes = append(notes, "Prometheus has no volume metrics of the kubelet (kubelet_volume_stats_used_bytes), so how full the volumes are is not known.")
		}
	}

	var prices map[string]float64
	loading := false
	if s.recommender != nil && !list.TypesHidden {
		priceCtx, stop := context.WithTimeout(ctx, storagePriceWait)
		prices, err = s.recommender.VolumePrices(priceCtx)
		// A price list being downloaded answers with the deadline.
		loading = errors.Is(err, context.DeadlineExceeded) || errors.Is(err, awspricing.ErrCatalogLoading)
		stop()
		switch {
		case loading:
			notes = append(notes, "Prices are being downloaded from AWS. The first time takes a few minutes.")
		case err != nil:
			notes = append(notes, "The prices of volumes could not be read: "+err.Error())
		}
	}

	report := buildStorage(list.Volumes, used, prices)
	report.Notes = append(report.Notes, notes...)
	report.PricesLoading = loading
	report.Currency = recommender.Currency(s.config)
	report.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	if !loading {
		c.last, c.at = report, time.Now()
	}
	return report, nil
}

func buildStorage(volumes []kubernetes.Volume, used map[string]usage.VolumeUsage, prices map[string]float64) *StorageReport {
	r := &StorageReport{Volumes: []StorageVolume{}, Notes: []string{}}
	sum := &r.Summary
	for _, v := range volumes {
		sv := StorageVolume{Volume: v}
		if v.State != kubernetes.VolumePending && v.State != kubernetes.VolumeLost {
			sum.Volumes++
			sum.SizeGiB += v.SizeGiB
			if price := prices[v.EBSType]; price > 0 && v.EBSType != "" {
				cost := price * v.SizeGiB
				sv.CostPerMonth = &cost
				sum.CostPerMonth += cost
			} else {
				sum.Unpriced++
			}
		}
		cost := 0.0
		if sv.CostPerMonth != nil {
			cost = *sv.CostPerMonth
		}
		switch v.State {
		case kubernetes.VolumeUnused, kubernetes.VolumeReleased:
			sum.Unused++
			sum.UnusedGiB += v.SizeGiB
			sum.UnusedCostPerMonth += cost
		case kubernetes.VolumeInUse:
			u, ok := used[v.Namespace+"/"+v.Name]
			if !ok || !sameDisk(u.SizeGiB, v.SizeGiB) {
				break
			}
			share := min(u.UsedGiB/u.SizeGiB, 1)
			pct, gib := share*100, u.UsedGiB
			sv.UsedPercent, sv.UsedGiB = &pct, &gib
			sum.Measured++
			sum.MeasuredGiB += v.SizeGiB
			sum.UsedGiB += gib
			sum.EmptyCostPerMonth += cost * (1 - share)
		}
		r.Volumes = append(r.Volumes, sv)
	}
	return r
}

// sameDisk tells the reading of a volume from the reading of what it sits on:
// for a folder on the node or a network share, the kubelet reports the whole
// disk or share. A file system is a little smaller than its disk.
func sameDisk(fileSystem, volume float64) bool {
	return volume > 0 && fileSystem <= volume*1.05 && fileSystem >= volume*0.8
}

func storageItems(in attentionInput) []AttentionItem {
	if in.storage == nil {
		return nil
	}
	var full, unused []string
	fullest := 0.0
	for _, v := range in.storage.Volumes {
		name := v.Namespace + "/" + v.Name
		if v.UsedPercent != nil && *v.UsedPercent >= volumeFullPct {
			full = append(full, fmt.Sprintf("%s (%.0f%%)", name, *v.UsedPercent))
			fullest = max(fullest, *v.UsedPercent)
		}
		if v.State == kubernetes.VolumeUnused || v.State == kubernetes.VolumeReleased {
			unused = append(unused, name)
		}
	}
	var items []AttentionItem
	if len(full) > 0 {
		items = append(items, AttentionItem{
			ID: "volumes-full", Kind: "volumes-full", Severity: severityWarning, Basis: basisMeasured,
			Title:    fmt.Sprintf("%s almost full", are(len(full), "volume")),
			Evidence: []string{names(full) + "."},
			Action:   "See the volumes", Path: "/cluster/storage",
		})
	}
	sum := in.storage.Summary
	if len(unused) > 0 && sum.UnusedCostPerMonth > 0 {
		items = append(items, AttentionItem{
			ID: "volumes-unused", Kind: "volumes-unused", Severity: severitySaving, Basis: basisEstimated,
			Title: fmt.Sprintf("%s not used by any pod, for %s%.0f a month", are(len(unused), "volume"), in.currency, sum.UnusedCostPerMonth),
			Evidence: []string{
				names(unused) + ".",
				"A job, or a workload scaled to zero, may still need its volume: check before you delete it.",
			},
			CostPerHour: sum.UnusedCostPerMonth / hoursPerMonth,
			Action:      "See the volumes", Path: "/cluster/storage",
		})
	}
	return items
}

func are(n int, word string) string {
	if n == 1 {
		return "1 " + word + " is"
	}
	return count(n, word) + " are"
}
