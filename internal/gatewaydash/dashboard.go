// Package gatewaydash builds the Gateway page's team dashboard from the
// LiteLLM metrics in Prometheus: spend and budget, requests and errors,
// spend and tokens per day, one row per API key, and latency per model,
// for one team, model alias and API key (each optional) over a window.
//
// Every counter is read a day at a time (Counters) and filtered and summed
// here. A panel whose query fails or whose metric this LiteLLM version does
// not export is left empty and named in Errors or simply absent, so the page
// always renders what it can.
package gatewaydash

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Summary is the top row.
type Summary struct {
	Spend            *float64 `json:"spend"`
	Requests         *float64 `json:"requests"`
	Failed           *float64 `json:"failed"`
	ErrorRatePct     *float64 `json:"errorRatePct"`
	ActiveDevelopers *float64 `json:"activeDevelopers"`
	Throttled        *float64 `json:"throttled"` // HTTP 429s
	ZeroCost         *float64 `json:"zeroCost"`  // requests LiteLLM priced at $0
}

// Budget is a team's LiteLLM budget (only when a team is picked).
type Budget struct {
	Remaining      *float64 `json:"remaining"`
	Max            *float64 `json:"max"`
	RemainingShare *float64 `json:"remainingShare"` // 0..1
	HoursToReset   *float64 `json:"hoursToReset"`
}

// DayValue is one model's spend on one UTC day.
type DayValue struct {
	Day   string  `json:"day"` // YYYY-MM-DD
	Model string  `json:"model"`
	Value float64 `json:"value"`
}

// TokenDay is one UTC day's tokens (nil when the metric is not exported).
type TokenDay struct {
	Day    string   `json:"day"`
	Input  *float64 `json:"input"`
	Cached *float64 `json:"cached"`
	Output *float64 `json:"output"`
}

// Developer is one API key's row.
type Developer struct {
	Key             string   `json:"key"`
	Spend           *float64 `json:"spend"`
	Tokens          *float64 `json:"tokens"`
	Requests        *float64 `json:"requests"`
	Failed          *float64 `json:"failed"`
	BudgetRemaining *float64 `json:"budgetRemaining"`
	TTFTP95Seconds  *float64 `json:"ttftP95Seconds"`
}

// ModelStat is one model alias's latency and volume.
type ModelStat struct {
	Model          string   `json:"model"`
	Requests       *float64 `json:"requests"`
	Spend          *float64 `json:"spend"`
	TTFTP50Seconds *float64 `json:"ttftP50Seconds"`
	TTFTP95Seconds *float64 `json:"ttftP95Seconds"`
	// Fallbacks LiteLLM took for requests to this alias in the window,
	// and the ones that failed too.
	Fallbacks       *float64 `json:"fallbacks"`
	FailedFallbacks *float64 `json:"failedFallbacks"`
}

// Deployment is one LiteLLM deployment (a backend behind a model alias)
// and its state now: 0 healthy, 1 partial outage, 2 complete outage.
// LiteLLM labels it by backend only, so it covers every team.
type Deployment struct {
	Model    string  `json:"model"` // litellm_model_name, e.g. hosted_vllm/meta-llama/Llama-3.3-70B-Instruct
	APIBase  string  `json:"apiBase"`
	Provider string  `json:"provider"`
	State    float64 `json:"state"`
}

// Route is one path a request took through LiteLLM over the window: the
// caller (team, API key), the alias it asked for, the model group that
// served it (another group than the alias = a fallback) and the deployment.
// From litellm_deployment_success_responses / _failure_responses, which
// carry all of these labels on one series.
type Route struct {
	Team       string  `json:"team"`
	Key        string  `json:"key"`
	Alias      string  `json:"alias"`
	ModelGroup string  `json:"modelGroup"`
	Deployment string  `json:"deployment"` // litellm_model_name
	APIBase    string  `json:"apiBase"`
	Provider   string  `json:"provider"`
	Requests   float64 `json:"requests"` // successful responses
	Failures   float64 `json:"failures"`
}

// TeamStat is what the routing map flags on a caller: 429s over the window
// and the team budget now (nil when not exported or not set).
type TeamStat struct {
	Team            string   `json:"team"`
	Throttled       *float64 `json:"throttled"`
	BudgetRemaining *float64 `json:"budgetRemaining"`
	BudgetMax       *float64 `json:"budgetMax"`
}

// ModelSpeed is a model group's output speed. LiteLLM labels it by model
// group only, so it covers every team.
type ModelSpeed struct {
	ModelGroup      string  `json:"modelGroup"`
	TokensPerSecond float64 `json:"tokensPerSecond"`
}

// Options lists what the filters can pick in the window: every team, the
// models the team used and the keys under the team and model.
type Options struct {
	Teams  []string `json:"teams"`
	Models []string `json:"models"`
	Keys   []string `json:"keys"`
}

// Dashboard is the whole page.
type Dashboard struct {
	Team  string    `json:"team"`
	Model string    `json:"model"`
	Key   string    `json:"key"`
	Range string    `json:"range"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	// MeasuredSince is the first day with metrics when that is after From:
	// Prometheus keeps no older ones, or did not read this gateway yet.
	MeasuredSince *time.Time        `json:"measuredSince,omitempty"`
	Summary       Summary           `json:"summary"`
	Budget        *Budget           `json:"budget"`
	SpendByDay    []DayValue        `json:"spendByDay"`
	TokensByDay   []TokenDay        `json:"tokensByDay"`
	Developers    []Developer       `json:"developers"`
	Models        []ModelStat       `json:"models"`
	OutputSpeed   []ModelSpeed      `json:"outputSpeed"`
	Deployments   []Deployment      `json:"deployments"`
	Routes        []Route           `json:"routes"`
	Teams         []TeamStat        `json:"teams"`
	Options       Options           `json:"options"`
	Errors        map[string]string `json:"errors,omitempty"`
}

// Querier is the part of Prom the dashboard uses.
type Querier interface {
	Query(ctx context.Context, q string, at time.Time) ([]Sample, error)
}

func ptr(v float64) *float64 { return &v }

// scalar is the single value of a one-series result (nil when empty).
func scalar(s []Sample) *float64 {
	if len(s) == 0 {
		return nil
	}
	return ptr(s[0].Value)
}

// byLabel maps a label's values to their sample value.
func byLabel(s []Sample, label string) map[string]float64 {
	out := make(map[string]float64, len(s))
	for _, x := range s {
		if v := x.Metric[label]; v != "" {
			out[v] = x.Value
		}
	}
	return out
}

func lookup(m map[string]float64, k string) *float64 {
	if v, ok := m[k]; ok {
		return ptr(v)
	}
	return nil
}

func sortedKeys(maps ...map[string]float64) []string {
	set := map[string]bool{}
	for _, m := range maps {
		for k := range m {
			if k != "" {
				set[k] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// positive drops what did not grow.
func positive(m map[string]float64) map[string]float64 {
	for k, v := range m {
		if v <= 0 {
			delete(m, k)
		}
	}
	return m
}

// Build reads what is missing and assembles the dashboard at now.
func Build(ctx context.Context, c *Counters, f Filter, now time.Time) (*Dashboard, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	if f.Range == "" {
		f.Range = "month"
	}
	b := &builder{c: c, f: f, w: f.window(now), now: now, days: map[*counterMetric][]dayRows{}, sums: map[*counterMetric]rows{}, gauges: map[string][]Sample{}, errs: map[string]string{}}
	b.run(ctx)
	return b.assemble(), nil
}

type builder struct {
	c      *Counters
	f      Filter
	w      Window
	now    time.Time
	mu     sync.Mutex
	days   map[*counterMetric][]dayRows // whole days, from midnight, for the charts
	sums   map[*counterMetric]rows      // the window
	gauges map[string][]Sample
	errs   map[string]string
}

// panelsOf is where each counter is shown.
var panelsOf = map[*counterMetric][]string{
	mRequests: {"summary", "developers", "models", "routes", "options"}, mFailed: {"summary", "developers"},
	mSpend: {"summary", "spendByDay", "developers", "models"}, mTokens: {"developers"}, mZeroCost: {"summary"},
	mInput: {"tokensByDay"}, mCached: {"tokensByDay"}, mOutput: {"tokensByDay"},
	mTTFT: {"developers", "models"}, mFallbackOK: {"models"}, mFallbackNo: {"models"},
	mRouteOK: {"routes"}, mRouteFail: {"routes"}, mSpeedSum: {"outputSpeed"}, mSpeedCount: {"outputSpeed"},
}

// gaugeQuery is a value of now, not a count over the window.
type gaugeQuery struct{ name, panel, query string }

func (f Filter) gauges() []gaugeQuery {
	team := Filter{Team: f.Team}.matchers()
	out := []gaugeQuery{
		{"devBudget", "developers", fmt.Sprintf("max by (%s) (litellm_remaining_api_key_budget_metric%s)", LabelKey, Filter{Team: f.Team, Key: f.Key}.matchers())},
		// Labelled by backend only, so not filtered.
		{"deployments", "deployments", "max by (litellm_model_name, api_base, api_provider) (litellm_deployment_state)"},
		{"teamBudgetLeft", "routes", fmt.Sprintf("max by (%s) (litellm_remaining_team_budget_metric%s)", LabelTeam, team)},
		{"teamBudgetMax", "routes", fmt.Sprintf("max by (%s) (litellm_team_max_budget_metric%s)", LabelTeam, team)},
	}
	if f.Team != "" {
		out = append(out, gaugeQuery{"budgetHours", "budget", "max(litellm_team_budget_remaining_hours_metric" + team + ")"})
	}
	return out
}

func (b *builder) run(ctx context.Context) {
	var wg sync.WaitGroup
	for m, panels := range panelsOf {
		wg.Add(1)
		go func() {
			defer wg.Done()
			days, err := b.c.days(ctx, m, b.w.From, b.w.To)
			var whole []dayRows
			if err == nil && (m == mSpend || panels[0] == "tokensByDay") {
				whole, err = b.c.days(ctx, m, midnight(b.w.From), b.w.To)
			}
			if err != nil {
				b.fail(err, panels...)
				return
			}
			sum := add(m, days)
			b.mu.Lock()
			defer b.mu.Unlock()
			b.sums[m], b.days[m] = sum, whole
			if m == mRequests {
				b.days[m] = days
			}
		}()
	}
	for _, g := range b.f.gauges() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := b.c.instant(ctx, g.query, b.now)
			if err != nil {
				b.fail(err, g.panel)
				return
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			b.gauges[g.name] = s
		}()
	}
	wg.Wait()
}

func (b *builder) fail(err error, panels ...string) {
	if errors.Is(err, context.DeadlineExceeded) {
		// What was read is kept, so the next answer has more.
		err = errors.New("not all days could be read in time, the next refresh goes on from here")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range panels {
		if _, seen := b.errs[p]; !seen {
			b.errs[p] = err.Error()
		}
	}
}

// buildRoutes joins success and failure responses on the path. Failure
// series may lack model_group; they join on the rest of the path.
func buildRoutes(ok, fail rows, w where) []Route {
	type pathKey struct{ team, key, alias, dep, base string }
	pk := func(m map[string]string) pathKey {
		return pathKey{m[LabelTeam], m[LabelKey], m[LabelModel], m["litellm_model_name"], m["api_base"]}
	}
	byPath := map[pathKey]*Route{}
	var order []pathKey
	get := func(m map[string]string) *Route {
		k := pk(m)
		r, seen := byPath[k]
		if !seen {
			r = &Route{Team: k.team, Key: k.key, Alias: k.alias, Deployment: k.dep, APIBase: k.base}
			byPath[k] = r
			order = append(order, k)
		}
		if r.ModelGroup == "" {
			r.ModelGroup = m["model_group"]
		}
		if r.Provider == "" {
			r.Provider = m["api_provider"]
		}
		return r
	}
	ok.each(w, func(m map[string]string, v float64) {
		if m["litellm_model_name"] != "" {
			get(m).Requests += v
		}
	})
	fail.each(w, func(m map[string]string, v float64) {
		if m["litellm_model_name"] != "" {
			get(m).Failures += v
		}
	})
	out := make([]Route, 0, len(order))
	for _, k := range order {
		if r := byPath[k]; r.Requests > 0 || r.Failures > 0 {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, c := out[i], out[j]
		if a.Requests+a.Failures != c.Requests+c.Failures {
			return a.Requests+a.Failures > c.Requests+c.Failures
		}
		return fmt.Sprint(a) < fmt.Sprint(c)
	})
	return out
}

func midnight(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func (b *builder) assemble() *Dashboard {
	r, g, w := b.sums, b.gauges, b.f.where()
	d := &Dashboard{Team: b.f.Team, Model: b.f.Model, Key: b.f.Key, Range: b.f.Range, From: b.w.From, To: b.w.To}
	for _, dr := range b.days[mRequests] {
		if len(dr.sums) > 0 {
			if dr.start.After(b.w.From) {
				d.MeasuredSince = &dr.start
			}
			break
		}
	}

	d.Summary = Summary{
		Spend: r[mSpend].total(w), Requests: r[mRequests].total(w), Failed: r[mFailed].total(w),
		Throttled: r[mRequests].total(w.and("status_code", "429")), ZeroCost: r[mZeroCost].total(w),
	}
	if d.Summary.Requests != nil {
		d.Summary.ActiveDevelopers = ptr(float64(len(positive(r[mRequests].by(LabelKey, w)))))
	}
	if d.Summary.Requests != nil && *d.Summary.Requests > 0 {
		d.Summary.ErrorRatePct = ptr(val(d.Summary.Failed) / *d.Summary.Requests * 100)
	}

	left, bmax := byLabel(g["teamBudgetLeft"], LabelTeam), byLabel(g["teamBudgetMax"], LabelTeam)
	if t := b.f.Team; t != "" {
		bu := &Budget{Remaining: lookup(left, t), Max: lookup(bmax, t), HoursToReset: scalar(g["budgetHours"])}
		if bu.Remaining != nil && bu.Max != nil && *bu.Max > 0 {
			bu.RemainingShare = ptr(*bu.Remaining / *bu.Max)
		}
		if bu.Remaining != nil || bu.Max != nil || bu.HoursToReset != nil {
			d.Budget = bu
		}
	}

	// Per day, the first one whole even when the window starts later that day.
	d.SpendByDay = []DayValue{}
	for _, dr := range b.days[mSpend] {
		for model, v := range dr.by(LabelModel, w) {
			if v > 0 {
				d.SpendByDay = append(d.SpendByDay, DayValue{Day: dr.start.Format(time.DateOnly), Model: model, Value: v})
			}
		}
	}
	sort.Slice(d.SpendByDay, func(i, j int) bool {
		a, c := d.SpendByDay[i], d.SpendByDay[j]
		if a.Day != c.Day {
			return a.Day < c.Day
		}
		return a.Model < c.Model
	})

	days := map[string]*TokenDay{}
	for _, m := range []*counterMetric{mInput, mCached, mOutput} {
		for _, dr := range b.days[m] {
			v := dr.total(w)
			if v == nil {
				continue
			}
			name := dr.start.Format(time.DateOnly)
			if days[name] == nil {
				days[name] = &TokenDay{Day: name}
			}
			switch m {
			case mInput:
				days[name].Input = v
			case mCached:
				days[name].Cached = v
			default:
				days[name].Output = v
			}
		}
	}
	d.TokensByDay = make([]TokenDay, 0, len(days))
	for _, td := range days {
		d.TokensByDay = append(d.TokensByDay, *td)
	}
	sort.Slice(d.TokensByDay, func(i, j int) bool { return d.TokensByDay[i].Day < d.TokensByDay[j].Day })

	// Developers, biggest spend first.
	spend, tokens, reqs, failed := r[mSpend].by(LabelKey, w), r[mTokens].by(LabelKey, w), r[mRequests].by(LabelKey, w), r[mFailed].by(LabelKey, w)
	budget, ttft := byLabel(g["devBudget"], LabelKey), r[mTTFT].quantiles(0.95, LabelKey, w)
	d.Developers = []Developer{}
	for _, k := range sortedKeys(spend, tokens, reqs) {
		d.Developers = append(d.Developers, Developer{
			Key: k, Spend: lookup(spend, k), Tokens: lookup(tokens, k), Requests: lookup(reqs, k), Failed: lookup(failed, k),
			BudgetRemaining: lookup(budget, k), TTFTP95Seconds: lookup(ttft, k),
		})
	}
	sort.SliceStable(d.Developers, func(i, j int) bool { return val(d.Developers[i].Spend) > val(d.Developers[j].Spend) })

	// Models, most requests first.
	mReq, spent := r[mRequests].by(LabelModel, w), r[mSpend].by(LabelModel, w)
	m50, m95 := r[mTTFT].quantiles(0.5, LabelModel, w), r[mTTFT].quantiles(0.95, LabelModel, w)
	mFb, mFbFail := r[mFallbackOK].by(LabelModel, w), r[mFallbackNo].by(LabelModel, w)
	d.Models = []ModelStat{}
	for _, m := range sortedKeys(mReq, spent) {
		d.Models = append(d.Models, ModelStat{
			Model: m, Requests: lookup(mReq, m), Spend: lookup(spent, m), TTFTP50Seconds: lookup(m50, m), TTFTP95Seconds: lookup(m95, m),
			Fallbacks: lookup(mFb, m), FailedFallbacks: lookup(mFbFail, m),
		})
	}
	sort.SliceStable(d.Models, func(i, j int) bool { return val(d.Models[i].Requests) > val(d.Models[j].Requests) })

	// Output speed: seconds per token, inverted.
	d.OutputSpeed = []ModelSpeed{}
	measured := r[mSpeedCount].by("model_group", nil)
	for group, secs := range r[mSpeedSum].by("model_group", nil) {
		if group != "" && secs > 0 && measured[group] > 0 {
			d.OutputSpeed = append(d.OutputSpeed, ModelSpeed{ModelGroup: group, TokensPerSecond: measured[group] / secs})
		}
	}
	sort.Slice(d.OutputSpeed, func(i, j int) bool { return d.OutputSpeed[i].ModelGroup < d.OutputSpeed[j].ModelGroup })

	// Deployments, worst state first.
	d.Deployments = []Deployment{}
	for _, s := range g["deployments"] {
		if m := s.Metric["litellm_model_name"]; m != "" {
			d.Deployments = append(d.Deployments, Deployment{Model: m, APIBase: s.Metric["api_base"], Provider: s.Metric["api_provider"], State: s.Value})
		}
	}
	sort.Slice(d.Deployments, func(i, j int) bool {
		a, c := d.Deployments[i], d.Deployments[j]
		if a.State != c.State {
			return a.State > c.State
		}
		if a.Model != c.Model {
			return a.Model < c.Model
		}
		return a.APIBase < c.APIBase
	})

	d.Routes = buildRoutes(r[mRouteOK], r[mRouteFail], w)
	thr := r[mRequests].by(LabelTeam, w.and("status_code", "429"))
	d.Teams = []TeamStat{}
	for _, t := range sortedKeys(thr, left, bmax) {
		d.Teams = append(d.Teams, TeamStat{Team: t, Throttled: lookup(thr, t), BudgetRemaining: lookup(left, t), BudgetMax: lookup(bmax, t)})
	}

	d.Options = Options{
		Teams:  sortedKeys(positive(r[mRequests].by(LabelTeam, nil))),
		Models: sortedKeys(positive(r[mRequests].by(LabelModel, Filter{Team: b.f.Team}.where()))),
		Keys:   sortedKeys(positive(r[mRequests].by(LabelKey, Filter{Team: b.f.Team, Model: b.f.Model}.where()))),
	}
	if len(b.errs) > 0 {
		d.Errors = b.errs
	}
	return d
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
