package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

// gpuWeek is 7 days with two GPUs from hour from to hour to (UTC, past 24 is the
// next day) that work 40% of the hours in works.
func gpuWeek(from, to int, works ...int) []usage.GPUHour {
	var out []usage.GPUHour
	for day := range 7 {
		for h := from; h < to; h++ {
			x := usage.GPUHour{At: time.Date(2030, 1, 7+day, h, 0, 0, 0, time.UTC), GPUs: 2}
			for _, w := range works {
				if h == w {
					x.BusyPercent, x.TopPercent = 40, 80
				}
			}
			out = append(out, x)
		}
	}
	return out
}

func TestQuietHours(t *testing.T) {
	got := quietHours(gpuWeek(3, 12, 6, 7, 9, 10, 11), 3)
	if len(got) != 1 || got[0].FromHour != 3 || got[0].ToHour != 6 || got[0].Days != 7 || got[0].GPUHours != 42 {
		t.Fatalf("quiet = %+v", got) // the hour at 8 alone is not worth a stop
	}
	if want := 6.0 * 3 * hoursPerMonth / 24; !near(got[0].CostPerMonth, want) {
		t.Errorf("cost = %v, want %v", got[0].CostPerMonth, want)
	}
	if got := quietHours(gpuWeek(0, 24, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20), 0); len(got) != 1 || got[0].FromHour != 21 || got[0].ToHour != 7 || got[0].text() != "from 21:00 to 07:00 UTC" {
		t.Errorf("over midnight = %+v", got)
	}
	if got := quietHours(gpuWeek(0, 24), 1); len(got) != 1 || got[0].text() != "at any hour" || got[0].GPUHours != 7*24*2 {
		t.Errorf("never = %+v", got)
	}
	week := gpuWeek(3, 6)
	if got := quietHours(week[:4*3], 1); len(got) != 0 {
		t.Errorf("four days say enough: %+v", got)
	}
	week[4].TopPercent = 5 // once, one GPU
	if got := quietHours(week, 1); len(got) != 0 {
		t.Errorf("one day of work does not count: %+v", got)
	}
}

func TestQuietHoursSaving(t *testing.T) {
	got := listSavings(savingsInput{gpuQuiet: []QuietHours{{FromHour: 3, ToHour: 6, Days: 6, CostPerMonth: 100}, {FromHour: 20, ToHour: 0, Days: 5, CostPerMonth: 50}}})
	if len(got) != 1 || got[0].PerMonth != 150 || !got[0].UpTo || got[0].Title != "The GPUs never worked from 03:00 to 06:00 UTC and from 20:00 to 00:00 UTC" || !strings.Contains(got[0].Mind[0], "5 days of the last 7") {
		t.Errorf("saving = %+v", got)
	}
}

// A node that only runs by day is never a day old, so the week has to say it.
func TestQuietWeekSaving(t *testing.T) {
	week := gpuWeek(3, 19, 9) // 40% in one hour of 16
	x := quietWeekSaving(week, 3)
	if x == nil || !near(x.PerMonth, 16*2*3*hoursPerMonth/24) || x.Title != "The GPUs worked 2% of the time they ran in the last 7 days" || !strings.Contains(x.Mind[0], "7 days") {
		t.Fatalf("saving = %+v", x)
	}
	if got := listSavings(savingsInput{gpuWeek: x}); len(got) != 1 || got[0].Kind != "quiet-gpu" || !got[0].UpTo {
		t.Errorf("savings = %+v", got)
	}
	day := &AttentionReport{Items: []AttentionItem{{Kind: "gpu-quiet", Title: "a day", CostPerHour: 6}}}
	if got := listSavings(savingsInput{gpuWeek: x, attention: day}); len(got) != 1 || got[0].Title != "a day" {
		t.Errorf("the same GPUs twice: %+v", got)
	}
	for name, got := range map[string]*Saving{
		"they work":            quietWeekSaving(gpuWeek(3, 9, 6, 7), 3),
		"four days":            quietWeekSaving(week[:4*16], 3),
		"no price":             quietWeekSaving(week, 0),
		"no GPUs":              quietWeekSaving(nil, 3),
		"never worked: see it": quietWeekSaving(gpuWeek(3, 19), 3), // the quiet hours have it
	} {
		if got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

type fakeGPUHours struct {
	hours []usage.GPUHour
	err   error
}

func (f fakeGPUHours) GPUHours(context.Context) ([]usage.GPUHour, error) { return f.hours, f.err }

func TestGetGPUHours(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ask := func(h *gpuHistory) (int, GPUHoursReport) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		s := mcpTestServer(t)
		s.gpuHistory = h
		s.getGPUHours(c)
		var r GPUHoursReport
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return w.Code, r
	}
	if code, r := ask(nil); code != 200 || r.Loading || r.Hours == nil {
		t.Errorf("without Prometheus = %d, %+v", code, r)
	}
	h := &gpuHistory{reader: fakeGPUHours{hours: gpuWeek(3, 7, 6)}}
	h.setPrice(&GPUCost{GPUs: 2, CostPerMonth: 2 * hoursPerMonth})
	if _, r := ask(h); !r.Loading {
		t.Errorf("before the first reading = %+v", r)
	}
	wait := func(h *gpuHistory) {
		for range 200 {
			if _, _, loading, _ := h.get(time.Now()); !loading {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("never read")
	}
	wait(h)
	if code, r := ask(h); code != 200 || r.Loading || len(r.Hours) != 28 || r.GPUHours != 56 || r.BusyPercent != 10 || len(r.Quiet) != 1 || !near(r.Quiet[0].CostPerMonth, 6.0*hoursPerMonth/24) {
		t.Errorf("report = %d, %+v", code, r)
	}
	down := &gpuHistory{reader: fakeGPUHours{err: errors.New("down")}}
	_, _, _, _ = down.get(time.Now())
	wait(down)
	if code, _ := ask(down); code != 502 {
		t.Errorf("Prometheus down = %d", code)
	}
}

func TestGPUPace(t *testing.T) {
	week := gpuWeek(3, 15) // half of each day
	now := time.Date(2030, 1, 14, 0, 0, 0, 0, time.UTC)
	month := 2 * 3.0 * hoursPerMonth
	p := gpuPace(week, 3, &GPUCost{CostPerMonth: month}, now)
	if p == nil || p.GPUHours != 7*12*2 || !near(p.CostPerMonth, month/2) || p.NowPerMonth != month {
		t.Fatalf("pace = %+v", p)
	}
	if p := gpuPace(week, 3, nil, now); p == nil || p.NowPerMonth != 0 || !near(p.CostPerMonth, month/2) {
		t.Errorf("at night = %+v", p)
	}
	for name, p := range map[string]*GPUPace{
		"no price":       gpuPace(week, 0, nil, now),
		"no hours":       gpuPace(nil, 3, nil, now),
		"three days":     gpuPace(week[4*12:], 3, nil, now),
		"runs all month": gpuPace(gpuWeek(0, 24), 3, &GPUCost{CostPerMonth: month}, now),
	} {
		if p != nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestGPUPaceText(t *testing.T) {
	money := func(v float64) string { return fmt.Sprintf("$%.0f", v) }
	text := func(r *CostReport) string {
		var b strings.Builder
		paceText(&b, r, money)
		return b.String()
	}
	r := &CostReport{CostSplit: CostSplit{CostPerMonth: 1000}, NewNodes: 1, NewNodesPerMonth: 900, GPUPace: &GPUPace{Days: 7, CostPerMonth: 450, NowPerMonth: 900, NewPerMonth: 900}}
	wantAll(t, text(r), "$900 a month is as if", "they cost $450, and the whole $550.")
	if strings.Contains(text(r), "started in the last 24 hours") {
		t.Error("says it twice: " + text(r))
	}
	r.CostPerMonth, r.NewNodesPerMonth, r.GPUPace.NowPerMonth, r.GPUPace.NewPerMonth = 100, 0, 0, 0
	wantAll(t, text(r), "No GPU node runs now", "$450 a month, $550 in all")
	r.Recorded = &CostPeriod{Days: 1, CostPerMonth: 700}
	if strings.Contains(text(r), "really ran") {
		t.Error("a day next to a week: " + text(r))
	}
	r.Recorded = &CostPeriod{Days: 7, CostPerMonth: 100}
	if text(r) != "" {
		t.Error("a whole week is recorded: " + text(r))
	}
}

func TestQuietGPUWeekNeedsAttention(t *testing.T) {
	in := attentionInput{now: time.Now(), currency: "$", gpuHours: gpuWeek(3, 19, 9), gpuPerHour: 3}
	got := buildAttention(in)
	if len(got) != 1 || got[0].Kind != "gpu-quiet-week" || got[0].Severity != severitySaving || got[0].CostPerHour <= 0 {
		t.Fatalf("got %+v", got)
	}
	text := strings.Join(got[0].Evidence, " ")
	for _, want := range []string{"a month at the hours they ran", "The GPUs never worked from", "holidays"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}

	in.gpuHours = gpuWeek(3, 19) // no work at all: the hours say it
	if got := buildAttention(in); len(got) != 1 || !strings.HasPrefix(got[0].Title, "The GPUs never worked") {
		t.Errorf("no work: got %+v", got)
	}
	in.gpuHours = gpuWeek(3, 9, 3, 4, 5, 6, 7, 8)
	if got := buildAttention(in); len(got) != 0 {
		t.Errorf("they work: got %+v", got)
	}
	in.gpuHours, in.gpuPerHour = gpuWeek(3, 19, 9), 0
	if got := buildAttention(in); len(got) != 0 {
		t.Errorf("no price: got %+v", got)
	}

	// A node that is a day old has its own item, which is not said twice.
	in.gpuPerHour = 3
	in.nodes = []kubernetes.NodeInfo{{Name: "gpu-1", GPUCapacity: 1, GPUPods: 1, CreationTime: in.now.Add(-48 * time.Hour).Format(time.RFC3339)}}
	in.gpuBusy = map[string]float64{"gpu-1": 2}
	for _, item := range buildAttention(in) {
		if item.Kind == "gpu-quiet-week" {
			t.Error("the week is there next to the day")
		}
	}
}
