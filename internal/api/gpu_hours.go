package api

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/recommender"
	"github.com/karpenter-optimizer/internal/usage"
)

const (
	gpuHoursTTL     = 30 * time.Minute
	gpuHoursRetry   = 5 * time.Minute
	gpuHoursTimeout = 2 * time.Minute

	// quietHourPct: below it no GPU did more in the hour than load a model.
	quietHourPct = 1.0
	// An hour of the day counts when GPUs ran in it on this many days, and a
	// stretch of such hours when it is worth a start or a stop.
	quietHourDays = 5
	minQuietHours = 2
	gpuHoursPart  = "hours without GPU work"
	gpuPricePart  = "savings on GPUs (there is no GPU node now, or it has no price)"
)

// QuietHours is a stretch of the day in which no GPU worked on any day.
type QuietHours struct {
	FromHour int `json:"fromHour"` // UTC
	ToHour   int `json:"toHour"`   // not in it; smaller than FromHour over midnight
	Days     int `json:"days"`     // on which GPUs ran then, the fewest of its hours
	// GPUHours is what ran in it in the last 7 days.
	GPUHours     float64 `json:"gpuHours"`
	CostPerMonth float64 `json:"costPerMonth"` // 0 without a price
}

// GPUHoursReport is how much the GPUs worked in each hour of the last days.
type GPUHoursReport struct {
	Hours []usage.GPUHour `json:"hours"` // without those that had no GPU
	Days  int             `json:"days"`  // looked at
	// GPUHours is how long GPUs ran, added up, and BusyPercent how much of it
	// they were running anything.
	GPUHours    float64      `json:"gpuHours"`
	BusyPercent float64      `json:"busyPercent"`
	Quiet       []QuietHours `json:"quiet"`
	Currency    string       `json:"currency"`
	Loading     bool         `json:"loading"`
}

type gpuHoursReader interface {
	GPUHours(context.Context) ([]usage.GPUHour, error)
}

// gpuHistory reads the hours of the GPUs in the background.
type gpuHistory struct {
	reader gpuHoursReader

	mu      sync.Mutex
	hours   []usage.GPUHour
	read    bool
	next    time.Time
	running bool
	err     error
	// perHour is what a GPU costs an hour, from the last GPU nodes there were:
	// at night there may be none. recorded is asked for it after a restart.
	perHour  float64
	recorded func() float64
}

// get returns what is known now and starts reading when that is old.
func (h *gpuHistory) get(now time.Time) (hours []usage.GPUHour, perHour float64, loading bool, err error) {
	if h == nil {
		return nil, 0, false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running && !now.Before(h.next) {
		h.running = true
		go h.load()
	}
	return h.hours, h.perHour, !h.read && h.err == nil, h.err
}

func (h *gpuHistory) load() {
	ctx, cancel := context.WithTimeout(context.Background(), gpuHoursTimeout)
	defer cancel()
	hours, err := h.reader.GPUHours(ctx)
	recorded := 0.0
	if h.recorded != nil {
		recorded = h.recorded()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.perHour == 0 {
		h.perHour = recorded
	}
	h.running, h.err, h.next = false, err, time.Now().Add(gpuHoursTTL)
	if err != nil {
		h.next = time.Now().Add(gpuHoursRetry) // what was read before still holds
		return
	}
	h.hours, h.read = hours, true
}

func (h *gpuHistory) setPrice(g *GPUCost) {
	if h == nil || g == nil || g.GPUs <= 0 || g.CostPerMonth <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.perHour = g.CostPerMonth / hoursPerMonth / g.GPUs
}

// gpuPace is nil without a price, when less than about a week is known, and
// when the GPU nodes of now cost what they did at the pace of that week.
func gpuPace(hours []usage.GPUHour, perHour float64, gpu *GPUCost, now time.Time) *GPUPace {
	if perHour <= 0 || len(hours) == 0 || now.Sub(hours[0].At) < (usage.GPUHourDays-1)*24*time.Hour {
		return nil
	}
	p := &GPUPace{Days: usage.GPUHourDays}
	for _, h := range hours {
		p.GPUHours += h.GPUs
	}
	p.CostPerMonth = p.GPUHours / usage.GPUHourDays * hoursPerMonth / 24 * perHour
	if gpu != nil {
		p.NowPerMonth = gpu.CostPerMonth
	}
	if math.Abs(p.CostPerMonth-p.NowPerMonth) < 0.1*max(p.CostPerMonth, p.NowPerMonth) {
		return nil
	}
	return p
}

// atPace is a month of the cluster with its GPU nodes at the hours they ran in
// the last days, at today's prices; 0 when that is not far from CostPerMonth.
func (r *CostReport) atPace() float64 {
	if r.GPUPace == nil {
		return 0
	}
	return r.CostPerMonth - r.GPUPace.NowPerMonth + r.GPUPace.CostPerMonth
}

// getGPUHours godoc
// @Summary      How much the GPUs worked, by hour
// @Description  Each hour of the last 7 days in which there were GPU nodes: how many GPUs, and how much of the hour they were running anything (DCGM exporter, Prometheus). quiet is the stretches of the day in which no GPU worked on any day, with what they cost in a month (estimated).
// @Tags         cluster
// @Produce      json
// @Success      200  {object}  GPUHoursReport
// @Failure      502  {object}  map[string]interface{}  "Prometheus could not be read"
// @Router       /costs/gpu-hours [get]
func (s *Server) getGPUHours(c *gin.Context) {
	hours, perHour, loading, err := s.gpuHistory.get(time.Now())
	if err != nil && len(hours) == 0 {
		c.JSON(502, gin.H{"error": err.Error()})
		return
	}
	r := buildGPUHours(hours, perHour)
	r.Loading = loading
	r.Currency = recommender.Currency(s.config)
	c.JSON(200, r)
}

func buildGPUHours(hours []usage.GPUHour, perHour float64) *GPUHoursReport {
	r := &GPUHoursReport{Hours: hours, Days: usage.GPUHourDays, Quiet: quietHours(hours, perHour)}
	if r.Hours == nil {
		r.Hours = []usage.GPUHour{}
	}
	busy := 0.0
	for _, h := range hours {
		r.GPUHours += h.GPUs
		busy += h.GPUs * h.BusyPercent
	}
	if r.GPUHours > 0 {
		r.BusyPercent = busy / r.GPUHours
	}
	return r
}

// quietHours finds the hours of the day in which GPUs ran on most days and
// worked on none, next to each other.
func quietHours(hours []usage.GPUHour, perHour float64) []QuietHours {
	type hourOfDay struct {
		days   int
		gpus   float64
		worked bool
	}
	var day [24]hourOfDay
	for _, h := range hours {
		d := &day[h.At.UTC().Hour()]
		d.gpus += h.GPUs
		d.worked = d.worked || h.TopPercent >= quietHourPct
		if h.GPUs >= 0.5 {
			d.days++
		}
	}
	quiet := func(i int) bool { d := day[i%24]; return !d.worked && d.days >= quietHourDays }
	out := []QuietHours{}
	start := 0 // after an hour that is not, so that a stretch over midnight is one
	for start < 24 && quiet(start) {
		start++
	}
	if start == 24 {
		start = 0
	}
	for i := start; i < start+24; i++ {
		if !quiet(i) {
			continue
		}
		q := QuietHours{FromHour: i % 24, Days: math.MaxInt}
		length := 0
		for ; i < start+24 && quiet(i); i++ {
			q.Days = min(q.Days, day[i%24].days)
			q.GPUHours += day[i%24].gpus
			length++
		}
		q.ToHour = i % 24
		if length < minQuietHours {
			continue
		}
		q.CostPerMonth = q.GPUHours / usage.GPUHourDays * hoursPerMonth / 24 * perHour
		out = append(out, q)
	}
	return out
}

func (q QuietHours) text() string {
	if q.FromHour == q.ToHour {
		return "at any hour"
	}
	return fmt.Sprintf("from %02d:00 to %02d:00 UTC", q.FromHour, q.ToHour)
}

// quietHoursSaving is what the GPU nodes cost while no GPU ever works.
func quietHoursSaving(quiet []QuietHours) Saving {
	x := Saving{
		Kind: "gpu-hours", UpTo: true, How: "Start the GPU nodes later or stop them earlier, so that they do not run in those hours.",
		Action: "See the hours", Path: "/cluster/costs",
	}
	var when []string
	days := math.MaxInt
	for _, q := range quiet {
		when = append(when, q.text())
		x.PerMonth += q.CostPerMonth
		days = min(days, q.Days)
	}
	x.Title = "The GPUs never worked " + strings.Join(when, " and ")
	x.Mind = []string{
		fmt.Sprintf("Measured: they ran in those hours on %s of the last %d, and none worked %.0f%% of any of them.", count(days, "day"), usage.GPUHourDays, quietHourPct),
		"A week of holidays looks the same.",
		"Models take time to load, and a GPU type that is hard to get may not be there later: some of those hours can be on purpose.",
	}
	return x
}

// quietWeekSaving is GPUs that hardly worked over the last days. The reading of
// 24 hours in "What needs attention" needs a node that is a day old, which one
// that only runs in working hours never is. nil when they worked more, ran on
// few days, have no price, or when the quiet hours say it all already.
func quietWeekSaving(hours []usage.GPUHour, perHour float64) *Saving {
	r := buildGPUHours(hours, perHour)
	days := map[string]bool{}
	for _, h := range hours {
		if h.GPUs >= 0.5 {
			days[h.At.UTC().Format(time.DateOnly)] = true
		}
	}
	perMonth := r.GPUHours / usage.GPUHourDays * hoursPerMonth / 24 * perHour
	if len(days) < quietHourDays || r.BusyPercent >= quietGPUPct || perMonth <= 0 {
		return nil
	}
	quiet := 0.0
	for _, q := range r.Quiet {
		quiet += q.CostPerMonth
	}
	if quiet > 0.95*perMonth {
		return nil
	}
	return &Saving{
		Kind: "quiet-gpu", UpTo: true, PerMonth: perMonth, How: quietGPUHow,
		Title: fmt.Sprintf("The GPUs worked %s of the time they ran in the last %d days", busyText(r.BusyPercent), usage.GPUHourDays),
		Mind: []string{
			fmt.Sprintf("Measured on the %s they ran. The amount is for the hours they were there, not for a whole month.", count(min(len(days), usage.GPUHourDays), "day")),
			"A loaded model holds its GPU also when nobody asks it anything.",
			"A week of holidays looks the same: look at a normal one first.",
		},
		Action: "See the hours", Path: "/cluster/costs",
	}
}
