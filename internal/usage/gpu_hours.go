package usage

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// GPUHourDays is how far back GPUHours reads.
const GPUHourDays = 7

// GPUHour is one hour of all the GPUs together.
type GPUHour struct {
	At time.Time `json:"at"` // its start
	// GPUs is how many there were. One that was there for half the hour counts half.
	GPUs float64 `json:"gpus"`
	// BusyPercent is the part of the hour a GPU was running anything, on
	// average, and TopPercent that of the one that worked the most.
	BusyPercent float64 `json:"busyPercent"`
	TopPercent  float64 `json:"topPercent"`
}

// GPUHours reads how much the GPUs worked in each whole hour of the last days,
// the oldest first, without the hours in which there were none. It asks for a
// day at a time, so that Prometheus never holds a week of samples.
func (p *Prometheus) GPUHours(ctx context.Context) ([]GPUHour, error) {
	type gpu struct{ host, id string }
	busy, count := map[gpu]map[int64]float64{}, map[gpu]map[int64]float64{}
	for ago := range GPUHourDays {
		for fn, into := range map[string]map[gpu]map[int64]float64{"avg": busy, "count": count} {
			q := fmt.Sprintf(`max by (Hostname, UUID) (%s_over_time(DCGM_FI_DEV_GPU_UTIL[1h]))[24h:1h]`, fn)
			if ago > 0 {
				q += fmt.Sprintf(" offset %dd", ago)
			}
			var result []struct {
				Metric map[string]string `json:"metric"`
				Values [][2]any          `json:"values"`
			}
			if err := p.ask(ctx, q, "matrix", &result); err != nil {
				return nil, err
			}
			for _, r := range result {
				key := gpu{r.Metric["Hostname"], r.Metric["UUID"]}
				if into[key] == nil {
					into[key] = map[int64]float64{}
				}
				for _, pair := range r.Values {
					end, isTime := pair[0].(float64)
					if v, ok := promValue(pair); ok && isTime {
						into[key][int64(end)] = v
					}
				}
			}
		}
	}
	hours := map[int64]*GPUHour{}
	for key, readings := range count {
		whole := 0.0 // readings of an hour it was there all the time
		for _, n := range readings {
			whole = max(whole, n)
		}
		for end, n := range readings {
			b, ok := busy[key][end]
			if !ok || n <= 0 {
				continue
			}
			h := hours[end]
			if h == nil {
				h = &GPUHour{At: time.Unix(end, 0).UTC().Add(-time.Hour)}
				hours[end] = h
			}
			h.GPUs += n / whole
			h.BusyPercent += b * n / whole // the sum, until all are in
			h.TopPercent = max(h.TopPercent, b)
		}
	}
	out := make([]GPUHour, 0, len(hours))
	for _, h := range hours {
		h.BusyPercent /= h.GPUs
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}
