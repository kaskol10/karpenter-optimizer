package api

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
)

const (
	// costRiseDays is how many whole days are compared with as many before them:
	// a week, so that both have the same days of the week.
	costRiseDays = 7
	// costRisePct is from when a cost went up enough to say it.
	costRisePct = 20.0
	// costRiseShare is how much of what the cluster cost the rise of a namespace
	// has to be.
	costRiseShare = 0.05
	// costRiseMin is the least it has to be in a month.
	costRiseMin = 20.0
	// costRiseTTL is how long the answer is kept: it is about days that are over.
	costRiseTTL = time.Hour
)

// costRise is a cost of a week, and of the week before for as many hours.
type costRise struct {
	namespace   string // empty for the cluster
	before, now float64
	most        string // what went up the most, and by how much
	mostBy      float64
}

func (r costRise) by() float64 { return r.now - r.before }

func (r costRise) enough(hours float64) bool {
	return r.by() >= r.before*costRisePct/100 && r.by()/hours*hoursPerMonth >= costRiseMin
}

func (r costRise) pct() string {
	if r.before < 0.005 {
		return ""
	}
	return fmt.Sprintf("%.0f%% ", r.by()/r.before*100)
}

func (r *costRise) add(name string, before, now float64) {
	r.before += before
	r.now += now
	if now-before > r.mostBy {
		r.most, r.mostBy = name, now-before
	}
}

// costRises is what cost much more in the last whole days than before.
type costRises struct {
	spent      *CostSpent
	cluster    *costRise  // nil when the whole did not go up that much
	namespaces []costRise // that did, the largest rise first
}

type costRiseCache struct {
	mu   sync.Mutex
	at   time.Time
	last *costRises
}

// readCostRises compares the last whole days with those before them. nil when
// not enough of both was recorded, and empty when nothing went up that much. Days that
// were worked out from Prometheus have less in them than recorded ones, so
// they raise no alarm.
func (s *Server) readCostRises(now time.Time) *costRises {
	if s.costHistory == nil {
		return nil
	}
	c := &s.costRises
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && now.Sub(c.at) < costRiseTTL && now.UTC().Day() == c.at.UTC().Day() {
		return c.last
	}
	p := lastDays(now.AddDate(0, 0, -1), costRiseDays)
	rows, err := s.spentRows(p)
	if err != nil {
		return nil // addBefore and the price rises say it in the log
	}
	spent := buildSpent(rows, spentFilter{}, now, p)
	s.addBefore(spent, rows, spentFilter{}, now, p, false)
	c.at, c.last = now, findCostRises(spent)
	return c.last
}

func findCostRises(spent *CostSpent) *costRises {
	b := spent.Before
	if b == nil || b.Filled || b.Cost <= 0 || spent.RecordedHours <= 0 || slices.ContainsFunc(spent.Days, func(d SpentDay) bool { return d.Filled }) {
		return nil
	}
	cluster := costRise{}
	by := map[string]*costRise{}
	add := func(r SpentRow, before, now float64) {
		cluster.add(spentName(r), before, now)
		if r.Namespace == "" {
			return
		}
		if by[r.Namespace] == nil {
			by[r.Namespace] = &costRise{namespace: r.Namespace}
		}
		by[r.Namespace].add(spentName(r), before, now)
	}
	for _, r := range spent.Rows {
		if r.Before != nil {
			add(r, *r.Before, r.Cost)
		}
	}
	for _, r := range b.Gone {
		add(r, r.Cost, 0)
	}
	// Some rows cannot be compared one by one; the sums have them.
	cluster.before, cluster.now = b.Cost, b.Now
	out := &costRises{spent: spent}
	if cluster.enough(spent.RecordedHours) {
		out.cluster = &cluster
	}
	for _, r := range by {
		if r.enough(spent.RecordedHours) && r.by() >= b.Now*costRiseShare {
			out.namespaces = append(out.namespaces, *r)
		}
	}
	slices.SortFunc(out.namespaces, func(a, b costRise) int {
		return cmp.Or(cmp.Compare(b.by(), a.by()), strings.Compare(a.namespace, b.namespace))
	})
	return out
}

// costRiseItems is one item: for the cluster when all of it went up, with the
// namespaces that did, or else for those namespaces.
func costRiseItems(in attentionInput) []AttentionItem {
	if in.costRises == nil || in.costRises.cluster == nil && len(in.costRises.namespaces) == 0 {
		return nil
	}
	rises, b := in.costRises, in.costRises.spent.Before
	money := func(v float64) string { return in.currency + whole(v) }
	item := AttentionItem{ID: "cost-rise", Kind: "cost-rise", Severity: severityInfo, Basis: basisEstimated, Action: "See what it went to"}
	top := rises.cluster
	if top != nil {
		item.Title = fmt.Sprintf("The cluster cost %smore than the week before", top.pct())
		item.Path = pathTo("/cluster/spend", "by", "namespace")
	} else {
		top = &rises.namespaces[0]
		item.Title = fmt.Sprintf("%s cost %smore than the week before", top.namespace, top.pct())
		item.Path = pathTo("/cluster/spend", "namespace", top.namespace)
		if n := len(rises.namespaces); n > 1 {
			item.Title = fmt.Sprintf("%d namespaces cost much more than the week before, %s the most", n, top.namespace)
			item.Path = pathTo("/cluster/spend", "by", "namespace")
		}
	}
	item.CostPerHour = top.by() / rises.spent.RecordedHours
	if top.mostBy > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("What went up the most: %s, +%s.", top.most, money(top.mostBy)))
	}
	last := rises.spent.To
	if day, err := time.Parse(costhistory.DayLayout, last); err == nil {
		last = day.Format("2 January")
	}
	item.Evidence = append(item.Evidence, fmt.Sprintf("%s in the %d days to %s, %s for as many hours of the %d before.", money(top.now), costRiseDays, last, money(top.before), costRiseDays))
	for _, r := range rises.namespaces[:min(len(rises.namespaces), maxNames)] {
		if r.namespace == top.namespace {
			continue
		}
		line := fmt.Sprintf("%s: %s, %s before.", r.namespace, money(r.now), money(r.before))
		if r.most != top.most {
			line += fmt.Sprintf(" Most of all %s, +%s.", r.most, money(r.mostBy))
		}
		item.Evidence = append(item.Evidence, line)
	}
	var prices []string
	for _, c := range b.Prices[:min(len(b.Prices), maxNames)] {
		if c.After > c.Before {
			prices = append(prices, fmt.Sprintf("%s (%+.0f%%)", priceName(c.What, c.Type), (c.After/c.Before-1)*100))
		}
	}
	if len(prices) > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("List prices went up in between: %s.", strings.Join(prices, ", ")))
	}
	if len(b.LeftOut) > 0 {
		item.Evidence = append(item.Evidence, fmt.Sprintf("Compared without %s, not recorded all the time.", b.leftOut()))
	}
	return []AttentionItem{item}
}
