package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

func TestStorageText(t *testing.T) {
	volumes := testVolumes()
	gone := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	volumes[4].ReleasedAt = &gone
	volumes = append(volumes,
		kubernetes.Volume{Namespace: "data", Name: "queue", EBSType: "gp3", SizeGiB: 50, State: kubernetes.VolumeInUse, Workloads: []string{"queue"}},
		kubernetes.Volume{Namespace: "data", Name: "broken", SizeGiB: 7, State: kubernetes.VolumeLost},
		kubernetes.Volume{Namespace: "data", Name: "idle", EBSType: "gp3", SizeGiB: 8, State: kubernetes.VolumeUnused, CreatedAt: gone},
	)
	r := buildStorage(volumes, map[string]usage.VolumeUsage{
		"shop/db":    {UsedGiB: 9.8, SizeGiB: 98},
		"shop/logs":  {UsedGiB: 9, SizeGiB: 9.8},
		"data/queue": {UsedGiB: 30, SizeGiB: 50},
	}, map[string][]float64{
		"shop/db":    {9.8, 9.8, 9.8, 9.8, 9.8},
		"data/queue": {20, 22, 24, 26, 28},
	}, map[string]float64{"gp3": 0.1})
	r.Notes = []string{"A note."}

	text := storageText(r, "", "$", noLink)
	wantAll(t, text, "A note.\n",
		"The cluster has 7 volumes of 223 GiB together, for $22 a month at list price (1 without a known price not counted).",
		"measured for 3 of them: 48.8 of 160 GiB hold data (30%)",
		"How fast they fill is read from the last 4 days.\n",
		"Almost full (measured):\n- shop/logs: 10 GiB gp3, $1.00 a month, 9.0 GiB used (92%), mounted by logs\n",
		"Full within 14 days at the pace of a normal day (estimated):\n- data/queue: 50 GiB gp3, $5.00 a month, 30.0 GiB used (60%), grows 2.00 GiB on a normal day, full in about 10 days, mounted by queue\n",
		"The claim lost its volume:\n- data/broken: 7 GiB\n",
		"- shop/old: 30 GiB gp3, $3.00 a month, its claim is gone since 2026-01-02\n- shop/forgotten: 20 GiB gp3, $2.00 a month\n- data/idle: 8 GiB gp3, $0.80 a month, created 2026-01-02\n",
		"- shop/db: 100 GiB gp3, $10 a month, 9.8 GiB used (10%), 20 GiB would do and save $8.00 a month, mounted by db\n",
		"cost nothing yet:\n- shop/waiting: 1000 GiB gp3\n",
		"The others:\n- shop/folder: 5 GiB, use not measured, mounted by web\n",
		"See them: /cluster/storage\n")
	if n := strings.Count(text, "shop/logs"); n != 1 {
		t.Errorf("a volume is listed %d times:\n%s", n, text)
	}

	text = storageText(r, "data", "$", noLink)
	wantAll(t, text, "Namespace data has 2 volumes of 58 GiB together, for $5.80 a month at list price.\n", "data/queue")
	if strings.Contains(text, "shop/") {
		t.Errorf("volumes of another namespace:\n%s", text)
	}
	wantAll(t, storageText(r, "typo", "$", noLink), "Namespace typo has no volumes with a disk.", "Namespaces with volumes: data, shop.")
	wantAll(t, storageText(&StorageReport{}, "", "$", noLink), "The cluster has no volumes with a disk.")
}

func TestStorageTextIsCut(t *testing.T) {
	r := &StorageReport{}
	for i := range mcpMaxLines + 2 {
		r.Volumes = append(r.Volumes, StorageVolume{Volume: kubernetes.Volume{Namespace: "shop", Name: fmt.Sprintf("v%d", i), SizeGiB: float64(i + 1), State: kubernetes.VolumeInUse}})
	}
	wantAll(t, storageText(r, "", "$", noLink), "17 volumes of 153 GiB together.\n", "The others:\n- shop/v16: 17 GiB", "...and 2 volumes more: ask for one namespace to see them")
	wantAll(t, storageText(r, "shop", "$", noLink), "...and 2 volumes more\n")
}
