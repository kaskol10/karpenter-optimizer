package api

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

type explainStorageArgs struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"Only the volumes of this namespace. Leave out for the whole cluster."`
}

func (s *Server) mcpExplainStorage(ctx context.Context, in explainStorageArgs) (string, error) {
	report, err := s.storageReport(ctx)
	if err != nil {
		return "", err
	}
	return storageText(report, strings.TrimSpace(in.Namespace), recommender.CurrencySymbol(s.config), s.link), nil
}

// volumeGroups are the lists of the answer. A volume is only in the first one
// that takes it, so the most urgent things are said once and at the top.
var volumeGroups = []struct {
	head  string
	takes func(StorageVolume) bool
}{
	{"Almost full (measured):", almostFull},
	{fmt.Sprintf("Full within %d days at the pace of a normal day (estimated):", volumeSoonDays), func(v StorageVolume) bool { return v.FullInDays != nil && *v.FullInDays <= volumeSoonDays }},
	{"The claim lost its volume:", func(v StorageVolume) bool { return v.State == kubernetes.VolumeLost }},
	{"Not used by any pod. A job, or a workload scaled to zero, may still need its volume, and a deleted volume does not come back:", unusedVolume},
	{fmt.Sprintf("Far larger than their data. The size that fits is twice the data and %d days of growth (estimated). A volume cannot shrink: its data has to be copied to a smaller one:", growthRoomDays), func(v StorageVolume) bool { return v.FitsGiB > 0 }},
	{"Waiting for a disk, so they cost nothing yet:", func(v StorageVolume) bool { return v.State == kubernetes.VolumePending }},
	{"The others:", func(StorageVolume) bool { return true }},
}

func unusedVolume(v StorageVolume) bool {
	return v.State == kubernetes.VolumeUnused || v.State == kubernetes.VolumeReleased
}

func storageText(r *StorageReport, namespace, currency string, link func(string) string) string {
	var b strings.Builder
	groups := make([][]StorageVolume, len(volumeGroups))
	elsewhere := map[string]bool{}
	var disks, priced, measured int
	var size, cost, used, usedOf float64
	for _, v := range r.Volumes {
		if namespace != "" && v.Namespace != namespace {
			elsewhere[v.Namespace] = true
			continue
		}
		if v.State != kubernetes.VolumePending && v.State != kubernetes.VolumeLost {
			disks++
			size += v.SizeGiB
		}
		if v.CostPerMonth != nil {
			priced++
			cost += *v.CostPerMonth
		}
		if v.UsedGiB != nil && !unusedVolume(v) {
			measured++
			used += *v.UsedGiB
			usedOf += v.SizeGiB
		}
		for i, g := range volumeGroups {
			if g.takes(v) {
				groups[i] = append(groups[i], v)
				break
			}
		}
	}
	for _, note := range r.Notes {
		b.WriteString(note + "\n")
	}
	where := "The cluster"
	if namespace != "" {
		where = "Namespace " + namespace
	}
	if disks == 0 {
		fmt.Fprintf(&b, "%s has no volumes with a disk.\n", where)
	} else {
		fmt.Fprintf(&b, "%s has %s of %.0f GiB together", where, count(disks, "volume"), size)
		if priced > 0 {
			fmt.Fprintf(&b, ", for %s a month at list price", moneyText(currency, cost))
			if priced < disks {
				fmt.Fprintf(&b, " (%d without a known price not counted)", disks-priced)
			}
		}
		b.WriteString(".\n")
		// A single volume says it on its own line, of its file system, which is
		// a little smaller than the disk.
		if measured > 1 {
			fmt.Fprintf(&b, "How full they are is measured for %d of them: %.1f of %.0f GiB hold data (%s).\n", measured, used, usedOf, percent(used, usedOf))
		}
	}
	if days := r.Summary.GrowthDays; days > 0 && disks > 0 {
		fmt.Fprintf(&b, "How fast they fill is read from the last %s.\n", count(days, "day"))
	}
	if namespace != "" && len(elsewhere) > 0 && disks == 0 {
		fmt.Fprintf(&b, "Namespaces with volumes: %s.\n", strings.Join(sortedKeysOf(elsewhere), ", "))
	}

	for i, list := range groups {
		if len(list) == 0 {
			continue
		}
		// The first two lists by what is full first, the rest by what they
		// give back, cost and size.
		sort.SliceStable(list, func(a, z int) bool {
			x, y := list[a], list[z]
			switch {
			case i == 0:
				return *x.UsedPercent > *y.UsedPercent
			case i == 1:
				return *x.FullInDays < *y.FullInDays
			case x.SavePerMonth != y.SavePerMonth:
				return x.SavePerMonth > y.SavePerMonth
			case monthly(x) != monthly(y):
				return monthly(x) > monthly(y)
			}
			return x.SizeGiB > y.SizeGiB
		})
		b.WriteString(volumeGroups[i].head + "\n")
		for n, v := range list {
			if n == mcpMaxLines {
				more := count(len(list)-n, "volume")
				if namespace == "" {
					fmt.Fprintf(&b, "...and %s more: ask for one namespace to see them\n", more)
				} else {
					fmt.Fprintf(&b, "...and %s more\n", more)
				}
				break
			}
			b.WriteString("- " + volumeText(v, currency) + "\n")
		}
	}
	fmt.Fprintf(&b, "See them: %s\n", link("/cluster/storage"))
	return b.String()
}

func monthly(v StorageVolume) float64 {
	if v.CostPerMonth == nil {
		return 0
	}
	return *v.CostPerMonth
}

func volumeText(v StorageVolume, currency string) string {
	parts := []string{fmt.Sprintf("%s/%s: %.0f GiB", v.Namespace, v.Name, v.SizeGiB)}
	if kind := orText(v.EBSType, v.Class); kind != "" {
		parts[0] += " " + kind
	}
	if v.CostPerMonth != nil {
		parts = append(parts, moneyText(currency, *v.CostPerMonth)+" a month")
	}
	if v.UsedGiB != nil && v.UsedPercent != nil {
		text := fmt.Sprintf("%.1f GiB used (%.0f%%)", *v.UsedGiB, *v.UsedPercent)
		if v.MeasuredAt != nil {
			text += " when a pod last had it mounted, at " + v.MeasuredAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		parts = append(parts, text)
	} else if v.State == kubernetes.VolumeInUse {
		parts = append(parts, "use not measured")
	}
	// Less than this in a day is noise.
	if g := v.GrowthPerDayGiB; g != nil && *g >= 0.01 {
		text := fmt.Sprintf("grows %.2f GiB on a normal day", *g)
		if v.FullInDays != nil {
			text += fmt.Sprintf(", full in about %s", count(*v.FullInDays, "day"))
		}
		if v.LevelsAtGiB > 0 {
			text += fmt.Sprintf(" until about %.0f GiB (estimated), when Prometheus has all that it keeps", v.LevelsAtGiB)
		}
		parts = append(parts, text)
	}
	if v.FitsGiB > 0 {
		parts = append(parts, fmt.Sprintf("%.0f GiB would do and save %s a month", v.FitsGiB, moneyText(currency, v.SavePerMonth)))
	}
	if v.State == kubernetes.VolumeReleased {
		text := "its claim is gone"
		if v.ReleasedAt != nil {
			text += " since " + v.ReleasedAt.UTC().Format("2006-01-02")
		}
		parts = append(parts, text)
	} else if unusedVolume(v) && !v.CreatedAt.IsZero() {
		parts = append(parts, "created "+v.CreatedAt.UTC().Format("2006-01-02"))
	}
	if v.NotMountedDays > 0 {
		parts = append(parts, "not mounted in the last "+count(v.NotMountedDays, "day")+", as far as Prometheus saw")
	}
	if len(v.Workloads) > 0 {
		parts = append(parts, "mounted by "+names(v.Workloads))
	}
	return strings.Join(parts, ", ")
}
