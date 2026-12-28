package gatewaydash

import (
	"context"
	"sort"
	"time"
)

// FallbackReason is why requests left one model group for another: the
// exception LiteLLM got from the primary ("Hosted_vllm.InternalServerError",
// "…ContextWindowExceededError") and its HTTP status.
type FallbackReason struct {
	Reason    string  `json:"reason"`
	Status    string  `json:"status,omitempty"`
	Succeeded float64 `json:"succeeded"`
	Failed    float64 `json:"failed"`
}

// FallbackStat is the fallbacks LiteLLM took from one model group to
// another over a window: how many the fallback then served, how many failed
// there too, and why they happened, most frequent first.
type FallbackStat struct {
	From      string           `json:"from"` // requested_model
	To        string           `json:"to"`   // fallback_model
	Succeeded float64          `json:"succeeded"`
	Failed    float64          `json:"failed"`
	Reasons   []FallbackReason `json:"reasons"`
}

// RequestsByModel returns the requests per requested model over the
// filter's window (default 7d): what a fallback count is a share of.
func RequestsByModel(ctx context.Context, c *Counters, f Filter, now time.Time) (map[string]float64, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	if f.Range == "" {
		f.Range = "7d"
	}
	w := f.window(now)
	days, err := c.days(ctx, mRequests, w.From, w.To)
	if err != nil {
		return nil, err
	}
	out := add(mRequests, days).by(LabelModel, f.where())
	for k, v := range out {
		if k == "" || v < 0.5 {
			delete(out, k)
		}
	}
	return out, nil
}

// Fallbacks returns the fallbacks taken in the filter's window, busiest
// first, from litellm_deployment_successful_fallbacks / _failed_fallbacks
// (which carry both ends and the exception on one series). The default
// range is 7d.
func Fallbacks(ctx context.Context, c *Counters, f Filter, now time.Time) ([]FallbackStat, Window, error) {
	if err := f.Validate(); err != nil {
		return nil, Window{}, err
	}
	if f.Range == "" {
		f.Range = "7d"
	}
	w := f.window(now)
	ok, err := c.days(ctx, mFallbackOK, w.From, w.To)
	if err != nil {
		return nil, w, err
	}
	failed, err := c.days(ctx, mFallbackNo, w.From, w.To)
	if err != nil {
		return nil, w, err
	}

	type pair struct{ from, to string }
	stats := map[pair]*FallbackStat{}
	reasons := map[pair]map[[2]string]*FallbackReason{}
	count := func(r rows, failed bool) {
		// The same way out by any team and key.
		type path struct{ from, to, class, status string }
		sums := map[path]float64{}
		r.each(f.where(), func(m map[string]string, v float64) {
			sums[path{m[LabelModel], m["fallback_model"], m["exception_class"], m["exception_status"]}] += v
		})
		for p, v := range sums {
			// increase() extrapolates: under half a request is none.
			if v < 0.5 || p.from == "" || p.to == "" {
				continue
			}
			k := pair{p.from, p.to}
			st := stats[k]
			if st == nil {
				st = &FallbackStat{From: k.from, To: k.to}
				stats[k] = st
				reasons[k] = map[[2]string]*FallbackReason{}
			}
			rk := [2]string{p.class, p.status}
			r := reasons[k][rk]
			if r == nil {
				r = &FallbackReason{Reason: rk[0], Status: rk[1]}
				reasons[k][rk] = r
			}
			if failed {
				st.Failed += v
				r.Failed += v
			} else {
				st.Succeeded += v
				r.Succeeded += v
			}
		}
	}
	count(add(mFallbackOK, ok), false)
	count(add(mFallbackNo, failed), true)

	out := make([]FallbackStat, 0, len(stats))
	for k, st := range stats {
		for _, r := range reasons[k] {
			st.Reasons = append(st.Reasons, *r)
		}
		sort.Slice(st.Reasons, func(i, j int) bool {
			a, b := st.Reasons[i], st.Reasons[j]
			if a.Succeeded+a.Failed != b.Succeeded+b.Failed {
				return a.Succeeded+a.Failed > b.Succeeded+b.Failed
			}
			return a.Reason+a.Status < b.Reason+b.Status
		})
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Succeeded+a.Failed != b.Succeeded+b.Failed {
			return a.Succeeded+a.Failed > b.Succeeded+b.Failed
		}
		return a.From+"\x00"+a.To < b.From+"\x00"+b.To
	})
	return out, w, nil
}
