package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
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

	// How fast volumes fill changes slowly, so it is read now and then.
	growthTTL     = 30 * time.Minute
	growthRetry   = 5 * time.Minute
	firstRetry    = time.Minute // while nothing was read yet
	growthTimeout = 8 * time.Second
	// growthMinDays is how many days it takes to tell a habit from an accident.
	growthMinDays = 3
	// volumeSoonDays is from when a volume that is filling up needs attention.
	volumeSoonDays = 14
	// What a volume should keep: twice its data, and growthRoomDays of growth.
	growthRoomDays = 90
	volumeMinGiB   = 5.0
)

const growthNote = "How fast volumes fill, and which are far too large, is not known yet: " + askedAgain + "."

// StorageVolume is a volume with what it costs and how full it is.
type StorageVolume struct {
	kubernetes.Volume
	// UsedGiB and UsedPercent are measured: now, or at MeasuredAt when no pod has
	// it mounted now. nil when nothing measured them in the last week.
	UsedGiB     *float64 `json:"usedGiB,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	// MeasuredAt is when a running pod last had it mounted; nil when one has now.
	MeasuredAt *time.Time `json:"measuredAt,omitempty"`
	// NotMountedDays is for how many days Prometheus has seen no pod with it; 0
	// when it has, or cannot tell.
	NotMountedDays int `json:"notMountedDays,omitempty"`
	// CostPerMonth is the list price of its size; nil when not known.
	CostPerMonth *float64 `json:"costPerMonth,omitempty"`
	// GrowthPerDayGiB is how much it filled on a normal day of the last
	// GrowthDays: the median, so one large import does not count as a habit.
	// Negative when it empties, nil when too few days were measured.
	GrowthPerDayGiB *float64 `json:"growthPerDayGiB,omitempty"`
	GrowthDays      int      `json:"growthDays,omitempty"`
	// ChangeGiB is how much more it holds than GrowthDays ago, imports included.
	ChangeGiB float64 `json:"changeGiB,omitempty"`
	// FullInDays is an estimate: when it is full if every day is like that one.
	FullInDays *int `json:"fullInDays,omitempty"`
	// LevelsAtGiB is an estimate for the volume of a Prometheus: how much it
	// holds once it has all the days it keeps (KeepsDays) or the size it may
	// take. It grows until then, so it has no FullInDays when that fits.
	LevelsAtGiB float64 `json:"levelsAtGiB,omitempty"`
	KeepsDays   float64 `json:"keepsDays,omitempty"`
	// FitsGiB is a smaller size that would do, and SavePerMonth what it would
	// save (an estimate). Only when that is worth the work of copying the data.
	FitsGiB      float64 `json:"fitsGiB,omitempty"`
	SavePerMonth float64 `json:"savePerMonth,omitempty"`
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
	// Oversized counts the volumes with a FitsGiB.
	Oversized             int     `json:"oversized"`
	OversizedSavePerMonth float64 `json:"oversizedSavePerMonth"`
	GrowthDays            int     `json:"growthDays"` // days the growth was read from, 0 when not known
}

// StorageReport is the volumes of the cluster and what is not known about them.
type StorageReport struct {
	Volumes  []StorageVolume `json:"volumes"`
	Summary  StorageSummary  `json:"summary"`
	Currency string          `json:"currency"`
	// Notes say what is missing and why, for people.
	Notes []string `json:"notes"`
	// GrowthUnknown is true when Prometheus did not say yet how the volumes fill:
	// then none has a FitsGiB or FullInDays, which does not mean there is none.
	GrowthUnknown bool `json:"growthUnknown,omitempty"`
	// PricesLoading is true while the price list is being downloaded.
	PricesLoading bool   `json:"pricesLoading"`
	CheckedAt     string `json:"checkedAt"`
}

type storageCache struct {
	mu   sync.Mutex // held while building, so requests share one build
	at   time.Time
	last *StorageReport

	days   map[string][]float64 // see VolumeDays
	daysAt time.Time            // when to read them again
	keeps  map[string]usage.Retention

	// seen is the last reading of the volumes in asked, that have none now.
	seen   map[string]usage.VolumeUsage
	asked  []string
	seenAt time.Time // when to read them again
}

type volumeReader interface {
	Volumes(context.Context) (map[string]usage.VolumeUsage, error)
	VolumeDays(context.Context) (map[string][]float64, error)
	LastVolumes(context.Context, []string) (map[string]usage.VolumeUsage, error)
	Retentions(context.Context) (map[string]usage.Retention, error)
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
	if s.volumeUsage == nil {
		notes = append(notes, "How full the volumes are is not known: it needs Prometheus (PROMETHEUS_URL).")
	} else if used, err = s.volumeUsage.Volumes(ctx); err != nil {
		notes = append(notes, "How full the volumes are could not be read: "+err.Error())
	} else if len(used) == 0 {
		notes = append(notes, "Prometheus has no volume metrics of the kubelet (kubelet_volume_stats_used_bytes), so how full the volumes are is not known.")
	} else if time.Now().After(c.daysAt) {
		daysCtx, stop := context.WithTimeout(ctx, growthTimeout)
		days, daysErr := s.volumeUsage.VolumeDays(daysCtx)
		stop()
		if daysErr == nil {
			c.days, c.daysAt = days, time.Now().Add(growthTTL)
			// Only corrects the days: without it they are as for any volume.
			keepsCtx, stop := context.WithTimeout(ctx, growthTimeout)
			if keeps, err := s.volumeUsage.Retentions(keepsCtx); err == nil {
				c.keeps = keeps
			}
			stop()
		} else {
			log.Printf("storage: how volumes fill could not be read: %v", daysErr)
			c.daysAt = time.Now().Add(growthRetry) // the days read before still say how it goes
			if c.days == nil {
				c.daysAt = time.Now().Add(firstRetry)
			}
		}
	}

	growthUnknown := len(used) > 0 && c.days == nil
	if growthUnknown {
		notes = append(notes, growthNote)
	}
	var last map[string]usage.VolumeUsage
	if len(used) > 0 {
		last = c.lastSeen(ctx, s.volumeUsage, unmounted(list.Volumes, used))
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

	report := buildStorage(list.Volumes, used, c.days, prices)
	report.addLast(used, last, c.days)
	levelOff(report.Volumes, c.keeps)
	report.Notes = append(report.Notes, notes...)
	report.PricesLoading = loading
	report.GrowthUnknown = growthUnknown
	report.Currency = recommender.Currency(s.config)
	report.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	if !loading {
		c.last, c.at = report, time.Now()
	}
	return report, nil
}

func buildStorage(volumes []kubernetes.Volume, used map[string]usage.VolumeUsage, days map[string][]float64, prices map[string]float64) *StorageReport {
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
			sum.measured(&sv, u, days[v.Namespace+"/"+v.Name])
		}
		r.Volumes = append(r.Volumes, sv)
	}
	return r
}

// measured adds the reading of a volume in use.
func (sum *StorageSummary) measured(v *StorageVolume, u usage.VolumeUsage, atEnd []float64) {
	v.hold(u)
	sum.Measured++
	sum.MeasuredGiB += v.SizeGiB
	sum.UsedGiB += *v.UsedGiB
	sum.EmptyCostPerMonth += monthly(*v) * (1 - *v.UsedPercent/100)
	v.fill(u, atEnd)
	sum.GrowthDays = max(sum.GrowthDays, v.GrowthDays)
	if v.FitsGiB > 0 {
		sum.Oversized++
		sum.OversizedSavePerMonth += v.SavePerMonth
	}
}

func (v *StorageVolume) hold(u usage.VolumeUsage) {
	pct, gib := min(u.UsedGiB/u.SizeGiB, 1)*100, u.UsedGiB
	v.UsedPercent, v.UsedGiB = &pct, &gib
}

// performanceBySize are the EBS types whose speed, or smallest size, depends on
// the size: a smaller one is not the same volume for less.
var performanceBySize = map[string]bool{"gp2": true, "st1": true, "sc1": true, "io1": true, "io2": true}

// fill works out from its readings at the end of each day how fast a volume fills, when it
// is full, and whether a smaller one would do.
func (v *StorageVolume) fill(u usage.VolumeUsage, atEnd []float64) {
	if len(atEnd) <= growthMinDays {
		return
	}
	v.GrowthDays = len(atEnd) - 1
	diffs := make([]float64, v.GrowthDays)
	for i := range diffs {
		diffs[i] = atEnd[i+1] - atEnd[i]
	}
	slices.Sort(diffs)
	normal := (diffs[(len(diffs)-1)/2] + diffs[len(diffs)/2]) / 2
	v.GrowthPerDayGiB = &normal
	v.ChangeGiB = atEnd[len(atEnd)-1] - atEnd[0]
	if normal > 0 {
		if days := (u.SizeGiB - u.UsedGiB) / normal; days < 365 {
			full := max(int(days), 0)
			v.FullInDays = &full
		}
	}
	if v.CostPerMonth == nil || performanceBySize[v.EBSType] {
		return
	}
	// The room to keep also counts the days that were not normal.
	mean := v.ChangeGiB / float64(v.GrowthDays)
	fits := max(math.Ceil(2*u.UsedGiB+growthRoomDays*max(normal, mean, 0)), volumeMinGiB)
	if save := *v.CostPerMonth * (1 - fits/v.SizeGiB); save >= minSaving {
		v.FitsGiB, v.SavePerMonth = fits, save
	}
}

// retentionSlack is for the block that is only deleted once all of it is too
// old: Prometheus makes them as long as a tenth of what it keeps.
const retentionSlack = 1.1

// levelOff corrects the volumes of Prometheus that do not have all the days yet
// that they keep: they grow every day until then, and no more after it.
func levelOff(volumes []StorageVolume, keeps map[string]usage.Retention) {
	for i := range volumes {
		v := &volumes[i]
		if v.FullInDays == nil || v.UsedGiB == nil || v.UsedPercent == nil || *v.UsedPercent <= 0 {
			continue
		}
		for pod, k := range keeps {
			namespace, name, _ := strings.Cut(pod, "/")
			// A claim of a StatefulSet is called after its template and its pod.
			if v.Namespace != namespace || !strings.HasSuffix(v.Name, "-"+name) {
				continue
			}
			top := math.Inf(1)
			if left := k.Days*retentionSlack - k.Has; k.Days > 0 && k.Has > 0 && left > 0 {
				top = *v.UsedGiB + *v.GrowthPerDayGiB*left
			}
			if k.GiB > 0 { // the log of the last hours comes on top
				top = min(top, max(k.GiB*retentionSlack, *v.UsedGiB))
			}
			if size := *v.UsedGiB * 100 / *v.UsedPercent; top < size {
				v.FullInDays, v.LevelsAtGiB, v.KeepsDays = nil, top, k.Days
			}
		}
	}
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
	var full []StorageVolume
	var filling, unused []string
	for _, v := range in.storage.Volumes {
		name := v.Namespace + "/" + v.Name
		if almostFull(v) {
			full = append(full, v)
		} else if v.FullInDays != nil && *v.FullInDays <= volumeSoonDays {
			filling = append(filling, fmt.Sprintf("%s holds %.1f of %.0f GiB and fills by %.1f GiB on a normal day: at that pace it is full in about %s.%s", name, *v.UsedGiB, v.SizeGiB, *v.GrowthPerDayGiB, count(*v.FullInDays, "day"), growAdvice(v, in.currency)))
		}
		if v.State == kubernetes.VolumeUnused || v.State == kubernetes.VolumeReleased {
			unused = append(unused, name)
		}
	}
	var items []AttentionItem
	if len(full) > 0 {
		slices.SortStableFunc(full, func(a, b StorageVolume) int { return cmp.Compare(*b.UsedPercent, *a.UsedPercent) })
		var evidence []string
		for _, v := range full[:min(len(full), maxNames)] {
			evidence = append(evidence, fullText(v)+growAdvice(v, in.currency))
		}
		if more := len(full) - maxNames; more > 0 {
			evidence = append(evidence, fmt.Sprintf("And %d more.", more))
		}
		items = append(items, AttentionItem{
			ID: "volumes-full", Kind: "volumes-full", Severity: severityWarning, Basis: basisMeasured,
			Title:    fmt.Sprintf("%s almost full", are(len(full), "volume")),
			Evidence: evidence,
			Action:   "See the volumes", Path: "/cluster/storage?show=full",
		})
	}
	if len(filling) > 0 {
		title := "1 volume fills up"
		if len(filling) > 1 {
			title = count(len(filling), "volume") + " fill up"
		}
		items = append(items, AttentionItem{
			ID: "volumes-filling", Kind: "volumes-filling", Severity: severityWarning, Basis: basisEstimated,
			Title:    fmt.Sprintf("%s within %d days", title, volumeSoonDays),
			Evidence: append(filling[:min(len(filling), maxNames):min(len(filling), maxNames)], fmt.Sprintf("Estimated from the use of the last %s.", count(in.storage.Summary.GrowthDays, "day"))),
			Action:   "See the volumes", Path: "/cluster/storage?show=filling",
		})
	}
	sum := in.storage.Summary
	if len(unused) > 0 && sum.UnusedCostPerMonth > 0 {
		items = append(items, AttentionItem{
			ID: "volumes-unused", Kind: "volumes-unused", Severity: severitySaving, Basis: basisEstimated,
			Title: fmt.Sprintf("%s not used by any pod, for %s%s a month", are(len(unused), "volume"), in.currency, whole(sum.UnusedCostPerMonth)),
			Evidence: []string{
				names(unused) + ".",
				notMountedText(in.storage.Volumes) + "A job, or a workload scaled to zero, may still need its volume: check before you delete it.",
			},
			CostPerHour: sum.UnusedCostPerMonth / hoursPerMonth,
			Action:      "See the volumes", Path: "/cluster/storage",
		})
	}
	return items
}

// fullText says how much room an almost full volume has left, how it got there
// and who writes to it.
func fullText(v StorageVolume) string {
	text := fmt.Sprintf("%s/%s is %.0f%% full: ", v.Namespace, v.Name, *v.UsedPercent)
	if free := *v.UsedGiB * (100/max(*v.UsedPercent, 1) - 1); free > 0 {
		text += memoryText(free) + " free"
	} else {
		text += "nothing free"
	}
	switch days := count(v.GrowthDays, "day"); {
	case v.FullInDays != nil:
		text += fmt.Sprintf(", and on a normal day it fills by %s: at that pace it is full in about %s", memoryText(*v.GrowthPerDayGiB), count(*v.FullInDays, "day"))
	case v.LevelsAtGiB > 0:
		text += fmt.Sprintf(", and it stops growing at about %s, when Prometheus has all that it keeps", memoryText(v.LevelsAtGiB))
	case v.GrowthDays > 0 && v.ChangeGiB >= v.SizeGiB/100:
		text += fmt.Sprintf(", and %s more in it than %s ago", memoryText(v.ChangeGiB), days)
	case v.GrowthDays > 0:
		text += ", and it has hardly grown in " + days
	}
	text += "."
	if v.MeasuredAt != nil {
		text += " That was at " + v.MeasuredAt.UTC().Format("15:04 UTC on 2 January") + ", when a pod last had it mounted."
	}
	if len(v.Workloads) > 0 {
		text += " Used by " + names(v.Workloads) + "."
	}
	return text
}

// growAdvice says whether a volume can be made larger and what that costs.
func growAdvice(v StorageVolume, currency string) string {
	switch {
	case v.CanGrow == nil:
		return ""
	case !*v.CanGrow:
		return " Its StorageClass does not let it grow: make room in it, or copy the data to a larger one."
	}
	text := " It can grow, by the storage request of its claim, but not shrink again"
	if v.CostPerMonth != nil && v.SizeGiB > 0 {
		text += fmt.Sprintf("; 10 GiB more cost %s a month", moneyText(currency, *v.CostPerMonth/v.SizeGiB*10))
	}
	return text + "."
}

func are(n int, word string) string {
	if n == 1 {
		return "1 " + word + " is"
	}
	return count(n, word) + " are"
}
