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
	if all, some := isNew["steady"]; len(isNew) != 4 || !isNew["ci"] || all || !some {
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
			NodePoolName: name, HasRecommendation: true, CurrentNodes: 1, RecommendedNodes: 1, CurrentCost: 100.0 / hoursPerMonth, RecommendedCost: 80.0 / hoursPerMonth, CostSavings: 20.0 / hoursPerMonth,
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
	recs[0].Average.SavePerMonth = 0.2
	if items := savingItems(attentionInput{currency: "$", savings: recs[:1]}); len(items) != 0 {
		t.Errorf("too little to need attention: %+v", items)
	}
	if got := (&Server{}).poolAverages(isNew, now); got != nil {
		t.Errorf("without a history: %v", got)
	}
}

// More nodes than usual for a few hours do not make the saving larger.
func TestPoolsWithMoreNodesThanUsual(t *testing.T) {
	pool := func(perMonth, to float64) recommender.NodePoolCapacityRecommendation {
		return recommender.NodePoolCapacityRecommendation{
			NodePoolName: "general", HasRecommendation: true, CurrentNodes: 6, CurrentInstanceTypes: []string{"m7g.xlarge (6)"}, CurrentCost: perMonth / hoursPerMonth,
			RecommendedNodes: 4, RecommendedInstanceTypes: []string{"m6g.xlarge"}, RecommendedCost: to / hoursPerMonth,
			CostSavings: (perMonth - to) / hoursPerMonth, CostSavingsPercent: (perMonth - to) / perMonth * 100, Risk: "low",
		}
	}
	averages := map[string]*recommender.PoolAverage{"general": {Nodes: 5, From: "2030-01-01", To: "2030-01-02", Some: true}}

	recs := []recommender.NodePoolCapacityRecommendation{pool(600, 400)}
	setAverages(recs, averages)
	if r := recs[0]; !near(savesPerMonth(r), 100) || !near(savesPercent(r), 20) || !strings.Contains(averageNote(r), "Some of its nodes came in the last day: 5 on average from 2030-01-01 to 2030-01-02, 6 now.") {
		t.Errorf("saving: %v a month, %v%%, %q", savesPerMonth(r), savesPercent(r), averageNote(r))
	}
	if averages["general"].SavePerMonth != 0 {
		t.Error("the average is shared by two sizings and must not change")
	}
	// Once the requests fit: 500 as usual, 300 with other nodes, 100 of it already.
	fitted := []recommender.NodePoolCapacityRecommendation{pool(600, 300)}
	setAverages(fitted, averages)
	if got := poolsThatFit(savingsResult{recs: recs, fitted: fitted}); len(got) != 1 || !near(got[0].CostPerMonth, 500) || !near(got[0].ToCostPerMonth, 300) || !near(got[0].AlreadyPerMonth, 100) {
		t.Errorf("requests that fit: %+v", got)
	}

	recs = []recommender.NodePoolCapacityRecommendation{pool(600, 490)}
	setAverages(recs, averages)
	if r := recs[0]; r.HasRecommendation || savesPerMonth(r) != 0 || r.RecommendedCost != r.CurrentCost || !strings.Contains(r.Reasoning, "at least 5% cheaper than that average") {
		t.Errorf("only cheaper than the nodes of now: %+v", r)
	}

	averages["general"].Nodes = 5.8
	recs = []recommender.NodePoolCapacityRecommendation{pool(600, 400)}
	setAverages(recs, averages)
	if recs[0].Average != nil || !near(savesPerMonth(recs[0]), 200) {
		t.Errorf("about as many as usual: %+v", recs[0].Average)
	}
}
