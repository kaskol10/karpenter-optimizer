package api

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/usage"
)

// maxLastVolumes is how many volumes are asked about, the largest first.
const maxLastVolumes = 50

// almostFull leaves out what no pod uses: nothing writes to it.
func almostFull(v StorageVolume) bool {
	return !unusedVolume(v) && v.UsedPercent != nil && *v.UsedPercent >= volumeFullPct
}

// unmounted is the claims that no running pod has mounted now, as when their
// pods wait for a node. A volume whose claim is gone is not one of them: its
// name can be that of a newer claim.
func unmounted(volumes []kubernetes.Volume, used map[string]usage.VolumeUsage) []string {
	var out []kubernetes.Volume
	for _, v := range volumes {
		if _, ok := used[v.Namespace+"/"+v.Name]; !ok && (v.State == kubernetes.VolumeInUse || v.State == kubernetes.VolumeUnused) {
			out = append(out, v)
		}
	}
	slices.SortStableFunc(out, func(a, b kubernetes.Volume) int { return cmp.Compare(b.SizeGiB, a.SizeGiB) })
	claims := []string{}
	for _, v := range out[:min(len(out), maxLastVolumes)] {
		claims = append(claims, v.Namespace+"/"+v.Name)
	}
	slices.Sort(claims)
	return claims
}

// lastSeen reads the last readings again when other volumes have none now, and
// else now and then. nil when they are not known.
func (c *storageCache) lastSeen(ctx context.Context, from volumeReader, claims []string) map[string]usage.VolumeUsage {
	if len(claims) == 0 {
		return nil
	}
	if slices.Equal(claims, c.asked) && time.Now().Before(c.seenAt) {
		return c.seen
	}
	ctx, stop := context.WithTimeout(ctx, growthTimeout)
	defer stop()
	seen, err := from.LastVolumes(ctx, claims)
	c.asked, c.seen, c.seenAt = claims, seen, time.Now().Add(growthTTL)
	if err != nil {
		log.Printf("storage: the last readings of volumes could not be read: %v", err)
		c.seen, c.seenAt = nil, time.Now().Add(growthRetry)
	}
	return c.seen
}

// addLast adds to the volumes that no pod has mounted now how full they were
// when one last had, or for how long none has.
func (r *StorageReport) addLast(used, last map[string]usage.VolumeUsage, days map[string][]float64) {
	if last == nil {
		return
	}
	// How long Prometheus has been reading volumes, and of which drivers.
	watched, drivers := 0, map[string]bool{}
	for _, d := range days {
		watched = max(watched, len(d)-1)
	}
	for _, v := range r.Volumes {
		if _, ok := used[v.Namespace+"/"+v.Name]; ok {
			drivers[v.Driver] = true
		}
	}
	asked := map[string]bool{}
	var volumes []kubernetes.Volume
	for _, v := range r.Volumes {
		volumes = append(volumes, v.Volume)
	}
	for _, claim := range unmounted(volumes, used) {
		asked[claim] = true
	}
	for i := range r.Volumes {
		v := &r.Volumes[i]
		key := v.Namespace + "/" + v.Name
		if !asked[key] || v.State == kubernetes.VolumeReleased {
			continue
		}
		u, seen := last[key]
		switch {
		case !seen:
			if watched >= growthMinDays && drivers[v.Driver] && !v.CreatedAt.IsZero() && time.Since(v.CreatedAt) > time.Duration(watched)*24*time.Hour {
				v.NotMountedDays = watched
			}
		case u.At.IsZero() || u.At.Before(v.CreatedAt) || !sameDisk(u.SizeGiB, v.SizeGiB):
			// Of an older claim with this name, or of the disk under it.
		case v.State == kubernetes.VolumeInUse:
			r.Summary.measured(v, u, days[key])
			v.MeasuredAt = &u.At
		default:
			v.hold(u)
			v.MeasuredAt = &u.At
		}
	}
}

// notMountedText says how many of the volumes that no pod uses were not mounted
// for days either, with a space after it.
func notMountedText(volumes []StorageVolume) string {
	unused, idle, days := 0, 0, 0
	for _, v := range volumes {
		if unusedVolume(v) {
			unused++
			if v.NotMountedDays > 0 {
				idle, days = idle+1, v.NotMountedDays
			}
		}
	}
	if idle == 0 {
		return ""
	}
	which := fmt.Sprintf("%d of them were", idle)
	if idle == 1 {
		which = "One of them was"
	}
	if idle == unused {
		which = "None of them was"
		return fmt.Sprintf("%s mounted in the last %s, as far as Prometheus saw. ", which, count(days, "day"))
	}
	return fmt.Sprintf("%s not mounted in the last %s, as far as Prometheus saw. ", which, count(days, "day"))
}
