package api

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

func testVolumes() []kubernetes.Volume {
	return []kubernetes.Volume{
		{Namespace: "shop", Name: "db", EBSType: "gp3", SizeGiB: 100, State: kubernetes.VolumeInUse, Workloads: []string{"db"}},
		{Namespace: "shop", Name: "logs", EBSType: "gp3", SizeGiB: 10, State: kubernetes.VolumeInUse, Workloads: []string{"logs"}},
		{Namespace: "shop", Name: "folder", SizeGiB: 5, State: kubernetes.VolumeInUse, Workloads: []string{"web"}},
		{Namespace: "shop", Name: "forgotten", EBSType: "gp3", SizeGiB: 20, State: kubernetes.VolumeUnused},
		{Namespace: "shop", Name: "old", EBSType: "gp3", SizeGiB: 30, State: kubernetes.VolumeReleased},
		{Namespace: "shop", Name: "waiting", EBSType: "gp3", SizeGiB: 1000, State: kubernetes.VolumePending},
	}
}

func testStorage() *StorageReport {
	return buildStorage(testVolumes(), map[string]usage.VolumeUsage{
		"shop/db":   {UsedGiB: 9.8, SizeGiB: 98},
		"shop/logs": {UsedGiB: 9, SizeGiB: 9.8},
		// A folder on the node: the reading is of the node's disk.
		"shop/folder": {UsedGiB: 60, SizeGiB: 80},
	}, nil, map[string]float64{"gp3": 0.1})
}

func TestBuildStorage(t *testing.T) {
	r := testStorage()
	sum := r.Summary
	if len(r.Volumes) != 6 || sum.Volumes != 5 || sum.SizeGiB != 165 || sum.Unpriced != 1 {
		t.Errorf("%d volumes, summary %+v", len(r.Volumes), sum)
	}
	if math.Abs(sum.CostPerMonth-16) > 1e-9 || sum.Unused != 2 || sum.UnusedGiB != 50 || math.Abs(sum.UnusedCostPerMonth-5) > 1e-9 {
		t.Errorf("summary = %+v", sum)
	}
	// 90% of $10 and 8% of $1.
	if sum.Measured != 2 || sum.MeasuredGiB != 110 || math.Abs(sum.EmptyCostPerMonth-(9+0.8/9.8)) > 1e-9 {
		t.Errorf("measured = %+v", sum)
	}
	for _, v := range r.Volumes {
		if v.Name == "folder" && (v.UsedPercent != nil || v.CostPerMonth != nil) {
			t.Errorf("folder = %+v", v)
		}
		if v.Name == "waiting" && v.CostPerMonth != nil {
			t.Error("a volume that does not exist yet has a cost")
		}
	}
}

func TestStorageAttention(t *testing.T) {
	items := storageItems(attentionInput{currency: "$", storage: testStorage()})
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].Title != "1 volume is almost full" || items[0].Severity != severityWarning || items[0].Evidence[0] != "shop/logs is 92% full: 819 MiB free. Used by logs." {
		t.Errorf("full = %+v", items[0])
	}
	if items[1].Title != "2 volumes are not used by any pod, for $5 a month" || items[1].Severity != severitySaving || math.Abs(items[1].CostPerHour-5.0/730) > 1e-9 {
		t.Errorf("unused = %+v", items[1])
	}
	if got := storageItems(attentionInput{}); got != nil {
		t.Errorf("without a report: %+v", got)
	}
}

// How fast a volume fills is that of a normal day, and a smaller size keeps
// room for its data and its growth.
func TestStorageGrowth(t *testing.T) {
	for name, tt := range map[string]struct {
		ebs        string
		used       float64
		days       []float64
		perDay     float64
		full       int // -1: not said
		fits, save float64
	}{
		"hardly grows":             {"gp3", 10, []float64{9.625, 9.75, 9.875, 10}, 0.125, -1, 32, 6.8},
		"grows into its size":      {"gp3", 20, []float64{5, 10, 15, 20}, 5, 15, 0, 0},
		"one import is no habit":   {"gp3", 3, []float64{1, 1, 3, 3, 3}, 0, -1, 51, 4.9}, // but room is kept for it
		"empties":                  {"gp3", 1, []float64{9, 5, 3, 1}, -2, -1, 5, 9.5},
		"too few days":             {"gp3", 1, []float64{1, 1, 1}, 0, -1, 0, 0},
		"its speed is by its size": {"gp2", 1, []float64{1, 1, 1, 1}, 0, -1, 0, 0},
	} {
		r := buildStorage([]kubernetes.Volume{{Namespace: "shop", Name: "db", EBSType: tt.ebs, SizeGiB: 100, State: kubernetes.VolumeInUse}},
			map[string]usage.VolumeUsage{"shop/db": {UsedGiB: tt.used, SizeGiB: 98}}, map[string][]float64{"shop/db": tt.days}, map[string]float64{"gp3": 0.1, "gp2": 0.1})
		v := r.Volumes[0]
		if known := len(tt.days) > growthMinDays; known != (v.GrowthPerDayGiB != nil) || known && math.Abs(*v.GrowthPerDayGiB-tt.perDay) > 1e-9 {
			t.Errorf("%s: growth %+v", name, v.GrowthPerDayGiB)
		}
		if (tt.full >= 0) != (v.FullInDays != nil) || tt.full >= 0 && *v.FullInDays != tt.full {
			t.Errorf("%s: full in %v", name, v.FullInDays)
		}
		if v.FitsGiB != tt.fits || math.Abs(v.SavePerMonth-tt.save) > 1e-9 || (r.Summary.Oversized == 1) != (tt.fits > 0) {
			t.Errorf("%s: fits %v for %v less, summary %+v", name, v.FitsGiB, v.SavePerMonth, r.Summary)
		}
	}
}

func TestStorageFullAttention(t *testing.T) {
	yes, no := true, false
	vol := func(name string, grow *bool) kubernetes.Volume {
		return kubernetes.Volume{Namespace: "shop", Name: name, EBSType: "gp3", SizeGiB: 100, State: kubernetes.VolumeInUse, CanGrow: grow, Workloads: []string{"web"}}
	}
	use := func(gib float64) usage.VolumeUsage { return usage.VolumeUsage{UsedGiB: gib, SizeGiB: 100} }
	r := buildStorage([]kubernetes.Volume{vol("import", &yes), vol("grows", &no), vol("still", nil)},
		map[string]usage.VolumeUsage{"shop/import": use(90), "shop/grows": use(94), "shop/still": use(86)},
		map[string][]float64{"shop/import": {70, 70, 70, 90, 90}, "shop/grows": {88, 90, 92, 94}, "shop/still": {86, 86, 86, 86}}, map[string]float64{"gp3": 0.1})
	items := storageItems(attentionInput{storage: r, currency: "$"})
	want := []string{
		"shop/grows is 94% full: 6 GiB free, and on a normal day it fills by 2 GiB: at that pace it is full in about 3 days. Used by web. Its StorageClass does not let it grow: make room in it, or copy the data to a larger one.",
		"shop/import is 90% full: 10 GiB free, and 20 GiB more in it than 4 days ago. Used by web. It can grow, by the storage request of its claim, but not shrink again; 10 GiB more cost $1.00 a month.",
		"shop/still is 86% full: 14 GiB free, and it has hardly grown in 3 days. Used by web.",
	}
	if len(items) != 1 || !slices.Equal(items[0].Evidence, want) || items[0].Path != "/cluster/storage?show=full" {
		t.Errorf("items = %+v", items)
	}
}

func TestStorageFillingAttention(t *testing.T) {
	r := buildStorage([]kubernetes.Volume{{Namespace: "shop", Name: "db", SizeGiB: 100, State: kubernetes.VolumeInUse}},
		map[string]usage.VolumeUsage{"shop/db": {UsedGiB: 78, SizeGiB: 98}}, map[string][]float64{"shop/db": {70, 72, 74, 76}}, nil)
	items := storageItems(attentionInput{storage: r})
	if len(items) != 1 || items[0].Title != "1 volume fills up within 14 days" || items[0].Basis != basisEstimated ||
		items[0].Evidence[0] != "shop/db holds 78.0 of 100 GiB and fills by 2.0 GiB on a normal day: at that pace it is full in about 10 days." || len(items[0].Evidence) != 2 {
		t.Errorf("items = %+v", items)
	}
}

type fakeVolumeReader struct{ err error }

func (f fakeVolumeReader) VolumeDays(context.Context) (map[string][]float64, error) {
	return nil, f.err
}

func (f fakeVolumeReader) LastVolumes(context.Context, []string) (map[string]usage.VolumeUsage, error) {
	return nil, f.err
}

func (f fakeVolumeReader) Retentions(context.Context) (map[string]usage.Retention, error) {
	return nil, f.err
}

// A Prometheus grows until it has all that it keeps.
func TestLevelOff(t *testing.T) {
	const claim = "data-prometheus-0"
	for name, c := range map[string]struct {
		keeps map[string]usage.Retention
		top   float64 // 0: it is full in 30 days, as any volume
	}{
		"has 9 of 14 days":      {map[string]usage.Retention{"monitoring/prometheus-0": {Days: 14, Has: 9.4}}, 40 + 2*6},
		"has all, still grows":  {map[string]usage.Retention{"monitoring/prometheus-0": {Days: 14, Has: 15.5}}, 0},
		"keeps too many days":   {map[string]usage.Retention{"monitoring/prometheus-0": {Days: 90, Has: 10}}, 0},
		"its size is limited":   {map[string]usage.Retention{"monitoring/prometheus-0": {Days: 90, Has: 10, GiB: 50}}, 55},
		"that limit is no help": {map[string]usage.Retention{"monitoring/prometheus-0": {GiB: 95}}, 0},
		"of somebody else":      {map[string]usage.Retention{"other/prometheus-0": {Days: 14, Has: 9}, "monitoring/prometheus-1": {Days: 14, Has: 9}}, 0},
		"nothing known":         {nil, 0},
	} {
		r := buildStorage([]kubernetes.Volume{{Namespace: "monitoring", Name: claim, SizeGiB: 100, State: kubernetes.VolumeInUse}},
			map[string]usage.VolumeUsage{"monitoring/" + claim: {UsedGiB: 40, SizeGiB: 100}}, map[string][]float64{"monitoring/" + claim: {32, 34, 36, 38, 40}}, nil)
		levelOff(r.Volumes, c.keeps)
		v := r.Volumes[0]
		if !near(v.LevelsAtGiB, c.top) || (v.FullInDays == nil) != (c.top > 0) {
			t.Errorf("%s: levels at %v, full in %v", name, v.LevelsAtGiB, v.FullInDays)
		}
		if text := volumeText(v, "$"); strings.Contains(text, "until about") != (c.top > 0) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

func (f fakeVolumeReader) Volumes(context.Context) (map[string]usage.VolumeUsage, error) {
	return nil, f.err
}

// What is not known is said, not left to look like a zero.
func TestStorageSaysWhatIsMissing(t *testing.T) {
	for want, reader := range map[string]volumeReader{
		"it needs Prometheus":           nil,
		"could not be read: timed out":  fakeVolumeReader{errors.New("timed out")},
		"no volume metrics of the kube": fakeVolumeReader{},
	} {
		s := mcpTestServer(t)
		s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
		s.volumeUsage = reader
		s.recommender = nil
		r, err := s.storageReport(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(r.Notes, " "), want) {
			t.Errorf("notes = %v, want %q", r.Notes, want)
		}
		if again, _ := s.storageReport(context.Background()); again != r {
			t.Error("the report was built twice within its cache time")
		}
	}
}

type slowDays struct {
	fakeVolumeReader
	days map[string][]float64
}

func (r slowDays) Volumes(context.Context) (map[string]usage.VolumeUsage, error) {
	return map[string]usage.VolumeUsage{"shop/db": {UsedGiB: 1, SizeGiB: 10}}, nil
}

func (r slowDays) VolumeDays(context.Context) (map[string][]float64, error) {
	if r.days == nil {
		return nil, errors.New("timed out")
	}
	return r.days, nil
}

// No volume is far too large while nobody knows how they fill, which is not the
// same as none being so.
func TestStorageGrowthUnknown(t *testing.T) {
	for _, c := range []struct {
		days    map[string][]float64
		unknown bool
	}{{nil, true}, {map[string][]float64{}, false}} {
		s := mcpTestServer(t)
		s.k8sClient = kubernetes.NewClientWithClientset(fake.NewClientset())
		s.volumeUsage, s.recommender = slowDays{days: c.days}, nil
		r, err := s.storageReport(context.Background())
		if err != nil || r.GrowthUnknown != c.unknown || strings.Contains(strings.Join(r.Notes, " "), "is not known yet: Prometheus did not answer") != c.unknown {
			t.Errorf("%+v, %v", r, err)
		}
		if wait := time.Until(s.storage.daysAt); (wait <= firstRetry) != c.unknown {
			t.Errorf("asked again in %s", wait)
		}
		missing := strings.Join(s.allSavings(context.Background()).Missing, ", ")
		if strings.Contains(missing, largePart+" ("+askedAgain+")") != c.unknown {
			t.Errorf("missing %q", missing)
		}
	}
}
