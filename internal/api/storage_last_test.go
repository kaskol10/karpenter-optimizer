package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

// A volume whose pods wait for a node is as full as when they last ran.
func TestStorageLastReading(t *testing.T) {
	old, at := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 9, 14, 30, 0, 0, time.UTC)
	volume := func(name, state string, created time.Time) kubernetes.Volume {
		return kubernetes.Volume{Namespace: "shop", Name: name, SizeGiB: 100, State: state, Driver: "disk", EBSType: "gp3", CreatedAt: created}
	}
	other := volume("other-driver", kubernetes.VolumeUnused, old)
	other.Driver = "share"
	volumes := []kubernetes.Volume{
		volume("db", kubernetes.VolumeInUse, old),
		volume("models", kubernetes.VolumeInUse, old),
		volume("left", kubernetes.VolumeUnused, old),
		volume("idle", kubernetes.VolumeUnused, old),
		volume("young", kubernetes.VolumeUnused, time.Now().Add(-time.Hour)),
		volume("again", kubernetes.VolumeUnused, time.Now().Add(-time.Hour)),
		volume("gone", kubernetes.VolumeReleased, old),
		other,
	}
	used := map[string]usage.VolumeUsage{"shop/db": {UsedGiB: 50, SizeGiB: 98}}
	days := map[string][]float64{"shop/db": {50, 50, 50, 50, 50, 50, 50}}
	claims := unmounted(volumes, used)
	if got := strings.Join(claims, " "); got != "shop/again shop/idle shop/left shop/models shop/other-driver shop/young" {
		t.Fatalf("claims = %s", got)
	}
	last := usage.VolumeUsage{UsedGiB: 90, SizeGiB: 98, At: at}
	r := buildStorage(volumes, used, days, map[string]float64{"gp3": 0.1})
	r.addLast(used, map[string]usage.VolumeUsage{"shop/models": last, "shop/left": last, "shop/again": last}, days)
	by := map[string]StorageVolume{}
	for _, v := range r.Volumes {
		by[v.Name] = v
	}
	if v := by["models"]; v.UsedGiB == nil || *v.UsedGiB != 90 || v.MeasuredAt == nil || !v.MeasuredAt.Equal(at) || !almostFull(v) {
		t.Errorf("models = %+v", v)
	}
	if v := by["left"]; v.UsedGiB == nil || v.MeasuredAt == nil || almostFull(v) {
		t.Errorf("left = %+v", v)
	}
	for name, want := range map[string]int{"db": 0, "left": 0, "idle": 6, "young": 0, "again": 0, "gone": 0, "other-driver": 0} {
		if v := by[name]; v.NotMountedDays != want || name != "db" && name != "left" && v.UsedGiB != nil {
			t.Errorf("%s = %+v, want %d days", name, v, want)
		}
	}
	if s := r.Summary; s.Measured != 2 || !near(s.UsedGiB, 140) {
		t.Errorf("summary = %+v", s)
	}

	items := storageItems(attentionInput{storage: r, currency: "$"})
	if len(items) != 2 || items[0].Title != "1 volume is almost full" {
		t.Fatalf("items = %+v", items)
	}
	wantAll(t, items[0].Evidence[0], "shop/models is 92% full: ", "That was at 14:30 UTC on 9 January, when a pod last had it mounted.")
	wantAll(t, items[1].Evidence[1], "One of them was not mounted in the last 6 days, as far as Prometheus saw. A job")
	wantAll(t, storageText(r, "", "$", func(p string) string { return p }), "Almost full (measured):\n- shop/models", "when a pod last had it mounted, at 2026-01-09 14:30 UTC", "not mounted in the last 6 days, as far as Prometheus saw", "measured for 2 of them")

	if got := notMountedText([]StorageVolume{by["idle"]}); got != "None of them was mounted in the last 6 days, as far as Prometheus saw. " {
		t.Errorf("text = %q", got)
	}
	if got := notMountedText([]StorageVolume{by["idle"], by["idle"], by["left"]}); !strings.HasPrefix(got, "2 of them were not mounted") {
		t.Errorf("text = %q", got)
	}
	if got := notMountedText([]StorageVolume{by["left"]}); got != "" {
		t.Errorf("text = %q", got)
	}
}

type lastReader struct {
	fakeVolumeReader
	calls *int
}

func (l lastReader) LastVolumes(_ context.Context, claims []string) (map[string]usage.VolumeUsage, error) {
	*l.calls++
	return map[string]usage.VolumeUsage{claims[0]: {}}, l.err
}

func TestLastSeenIsKept(t *testing.T) {
	calls := 0
	c, r, ctx := &storageCache{}, lastReader{calls: &calls}, context.Background()
	if c.lastSeen(ctx, r, nil) != nil || calls != 0 {
		t.Error("asked about nothing")
	}
	c.lastSeen(ctx, r, []string{"shop/a"})
	if got := c.lastSeen(ctx, r, []string{"shop/a"}); len(got) != 1 || calls != 1 {
		t.Errorf("%d calls, %v", calls, got)
	}
	r.err = errors.New("timed out")
	if got := c.lastSeen(ctx, r, []string{"shop/b"}); got != nil || calls != 2 {
		t.Errorf("another volume: %d calls, %v", calls, got)
	}
}
