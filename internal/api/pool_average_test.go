package api

import (
	"strings"
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/recommender"
)

func TestPoolsThatComeAndGo(t *testing.T) {
	now := time.Date(2030, 1, 3, 12, 0, 0, 0, time.UTC)
	node := func(age time.Duration) kubernetes.NodeInfo {
		return kubernetes.NodeInfo{CreationTime: now.Add(-age).Format(time.RFC3339)}
	}
	isNew := newPools([]kubernetes.NodePoolInfo{
		{Name: "ci", ActualNodes: []kubernetes.NodeInfo{node(time.Hour)}},
		{Name: "replaced", ActualNodes: []kubernetes.NodeInfo{node(2 * time.Hour)}},
		{Name: "added", ActualNodes: []kubernetes.NodeInfo{node(time.Hour)}},
		{Name: "steady", ActualNodes: []kubernetes.NodeInfo{node(time.Hour), node(80 * time.Hour)}},
		{Name: "none"},
	}, now)
	if len(isNew) != 3 || isNew["steady"] || isNew["none"] {
		t.Fatalf("new pools: %v", isNew)
	}

	store := costhistory.NewMemStore(costhistory.DefaultRetention)
	free := func(day, pool string, hours float64) costhistory.Row {
		return costhistory.Row{Day: day, Kind: costhistory.Free, Name: pool, Cost: 1, Units: hours}
	}
	if err := store.Add(now, []costhistory.Row{
		{Day: "2030-01-01", Kind: costhistory.Hours, Units: 24}, {Day: "2030-01-02", Kind: costhistory.Hours, Units: 24},
		free("2030-01-01", "ci", 1.8), free("2030-01-02", "ci", 3), free("2030-01-03", "ci", 12),
		free("2030-01-01", "replaced", 24), free("2030-01-02", "replaced", 24),
	}); err != nil {
		t.Fatal(err)
	}
	averages := (&Server{costHistory: store}).poolAverages(isNew, now)
	recs := []recommender.NodePoolCapacityRecommendation{}
	for _, name := range []string{"ci", "replaced", "added"} {
		recs = append(recs, recommender.NodePoolCapacityRecommendation{
			NodePoolName: name, HasRecommendation: true, CurrentNodes: 1, RecommendedNodes: 1, CurrentCost: 100.0 / hoursPerMonth, CostSavings: 20.0 / hoursPerMonth,
			CostSavingsPercent: 20, CurrentInstanceTypes: []string{"m7g.xlarge (1)"}, RecommendedInstanceTypes: []string{"m6g.xlarge"}, Risk: "low",
		})
	}
	setAverages(recs, averages)
	if a := recs[0].Average; a == nil || !near(a.Nodes, 0.1) || a.From != "2030-01-01" || a.To != "2030-01-02" || !near(savesPerMonth(recs[0]), 2) {
		t.Errorf("one that comes and goes: %+v, %v a month", a, savesPerMonth(recs[0]))
	}
	for _, r := range recs[1:] {
		if r.Average != nil || !near(savesPerMonth(r), 20) {
			t.Errorf("%s: %+v, want the nodes of now", r.NodePoolName, r.Average)
		}
	}

	const note = "0.1 on average from 2030-01-01 to 2030-01-02, 1 now"
	for _, x := range listSavings(savingsInput{pools: recs[:1]}) {
		if !near(x.PerMonth, 2) || !strings.Contains(strings.Join(x.Mind, " "), note) {
			t.Errorf("saving: %+v", x)
		}
	}
	text, err := savingsText(savingsResult{asOf: now, recs: recs}, "", "$", noLink)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, "Estimated saving: $42 a month", "ci: 1 node to 1 x m6g.xlarge, $2.00 less a month (20%), low risk. Its nodes come and go: "+note)
	text, _ = savingsText(savingsResult{asOf: now, recs: recs}, "ci", "$", noLink)
	wantAll(t, text, note, "Estimated saving: $2.00 a month")

	if items := savingItems(attentionInput{currency: "$", savings: recs[:1]}); len(items) != 1 || !strings.Contains(items[0].Title, "$2 less") {
		t.Errorf("attention: %+v", items)
	}
	recs[0].Average.Nodes = 0.01
	if items := savingItems(attentionInput{currency: "$", savings: recs[:1]}); len(items) != 0 {
		t.Errorf("too little to need attention: %+v", items)
	}
	if got := (&Server{}).poolAverages(isNew, now); got != nil {
		t.Errorf("without a history: %v", got)
	}
}
