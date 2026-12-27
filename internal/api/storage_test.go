package api

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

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
	}, map[string]float64{"gp3": 0.1})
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
	if items[0].Title != "1 volume is almost full" || items[0].Severity != severityWarning || items[0].Evidence[0] != "shop/logs (92%)." {
		t.Errorf("full = %+v", items[0])
	}
	if items[1].Title != "2 volumes are not used by any pod, for $5 a month" || items[1].Severity != severitySaving || math.Abs(items[1].CostPerHour-5.0/730) > 1e-9 {
		t.Errorf("unused = %+v", items[1])
	}
	if got := storageItems(attentionInput{}); got != nil {
		t.Errorf("without a report: %+v", got)
	}
}

type fakeVolumeReader struct{ err error }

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
