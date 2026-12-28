package usage

import (
	"context"
	"fmt"
)

// TrafficDays is how many days back Traffic reads.
const TrafficDays = 7

// Traffic reads the bytes each pod received from the network in each of the
// last days (24 hours, up to now), the latest first, keyed "namespace/pod". A
// pod has only the days it was there for from start to end.
//
// It takes one reading of the counters per day. A range over the days would
// make Prometheus read every sample in between.
func (p *Prometheus) Traffic(ctx context.Context) (map[string][]float64, error) {
	out := map[string][]float64{}
	var later map[string]float64
	for ago := 0; ago <= TrafficDays; ago++ {
		offset := ""
		if ago > 0 {
			offset = fmt.Sprintf(" offset %dd", ago)
		}
		samples, err := p.query(ctx, `sum by (namespace, pod) (container_network_receive_bytes_total{pod!="",interface!="lo"}`+offset+`)`)
		if err != nil {
			return nil, err
		}
		if len(samples) == 0 {
			break // before Prometheus's oldest
		}
		now := make(map[string]float64, len(samples))
		for _, s := range samples {
			key := s.Metric["namespace"] + "/" + s.Metric["pod"]
			now[key] = s.Value
			// Without the days in between, or with a counter that began again
			// (another pod of the same name), an older day says nothing.
			if end, ok := later[key]; ok && len(out[key]) == ago-1 && end >= s.Value {
				out[key] = append(out[key], end-s.Value)
			}
		}
		later = now
	}
	return out, nil
}
