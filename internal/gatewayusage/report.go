package gatewayusage

import "sort"

// Stat is the usage of one group (a key, a model, a day) or of the whole
// selection.
type Stat struct {
	Name string `json:"name,omitempty"`
	Counters
	// UncachedInput is Input minus Cached: the prompt tokens the model had to
	// read in full.
	UncachedInput float64 `json:"uncachedInput"`
	// Time to first token over the group's requests. nil when the gateway
	// recorded none (non-streamed models, or no traffic).
	TTFTP50Seconds  *float64 `json:"ttftP50Seconds"`
	TTFTP95Seconds  *float64 `json:"ttftP95Seconds"`
	TTFTWithin2sPct *float64 `json:"ttftWithin2sPct"`
}

// Report is the answer to one usage query.
type Report struct {
	Totals  Stat   `json:"totals"`
	ByKey   []Stat `json:"byKey"`
	ByModel []Stat `json:"byModel"`
	ByDay   []Stat `json:"byDay"`
}

type acc struct {
	c Counters
	b Buckets
}

func (a *acc) add(r Row) {
	a.c.add(r.Counters)
	if len(r.TTFT) > 0 {
		if a.b == nil {
			a.b = Buckets{}
		}
		a.b.add(r.TTFT)
	}
}

func (a *acc) stat(name string) Stat {
	s := Stat{Name: name, Counters: a.c, UncachedInput: a.c.Input - a.c.Cached}
	if s.UncachedInput < 0 {
		s.UncachedInput = 0
	}
	if v, ok := Quantile(a.b, 0.5); ok {
		s.TTFTP50Seconds = &v
	}
	if v, ok := Quantile(a.b, 0.95); ok {
		s.TTFTP95Seconds = &v
	}
	if v, ok := ShareWithin(a.b, 2); ok {
		pct := v * 100
		s.TTFTWithin2sPct = &pct
	}
	return s
}

// Build aggregates stored rows into a Report. Keys and models are ordered by
// tokens (input plus output), largest first; days in calendar order. Only
// days with usage appear.
func Build(rows []Row) Report {
	total := &acc{}
	byKey, byModel, byDay := map[string]*acc{}, map[string]*acc{}, map[string]*acc{}
	into := func(m map[string]*acc, name string, r Row) {
		a := m[name]
		if a == nil {
			a = &acc{}
			m[name] = a
		}
		a.add(r)
	}
	for _, r := range rows {
		total.add(r)
		into(byKey, r.APIKey, r)
		into(byModel, r.Model, r)
		into(byDay, r.Day, r)
	}
	list := func(m map[string]*acc, byName bool) []Stat {
		out := make([]Stat, 0, len(m))
		for name, a := range m {
			out = append(out, a.stat(name))
		}
		sort.Slice(out, func(i, j int) bool {
			ti, tj := out[i].Input+out[i].Output, out[j].Input+out[j].Output
			if byName || ti == tj {
				return out[i].Name < out[j].Name
			}
			return ti > tj
		})
		return out
	}
	return Report{
		Totals:  total.stat(""),
		ByKey:   list(byKey, false),
		ByModel: list(byModel, false),
		ByDay:   list(byDay, true),
	}
}
