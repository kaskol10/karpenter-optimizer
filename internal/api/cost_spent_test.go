package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/config"
	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
)

func spentTestRows(day string) []costhistory.Row {
	return []costhistory.Row{
		{Day: day, Kind: costhistory.Hours, Units: 12},
		{Day: day, Kind: costhistory.Workload, Namespace: "shop", Name: "web", Cost: 3, Units: 24},
		{Day: day, Kind: costhistory.Workload, Namespace: "shop", Name: "orders-worker", Cost: 1, Units: 12},
		{Day: day, Kind: costhistory.Workload, Namespace: "search", Name: "Web-index", Cost: 2, Units: 12},
		{Day: day, Kind: costhistory.Volumes, Namespace: "shop", Cost: 0.5, Units: 12},
		{Day: day, Kind: costhistory.Free, Name: "general", Cost: 4, Units: 36},
		{Day: day, Kind: costhistory.Storage},
		{Day: day, Kind: costhistory.Storage, Namespace: "shop", Name: "web", Units: 0.75},
		{Day: day, Kind: costhistory.GPU, Name: costhistory.GPUMoney, Units: 99},
	}
}

func TestSpent(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	rows := append(spentTestRows("2030-01-06"), spentTestRows("2030-01-07")...)
	rows = append(rows, spentTestRows("2029-12-31")...) // before the first day

	all := buildSpent(rows, spentFilter{}, now, lastDays(now, 7))
	if all.From != "2030-01-01" || all.To != "2030-01-07" || len(all.Days) != 7 || !near(all.Hours, 156) || !near(all.RecordedHours, 24) {
		t.Errorf("days: %+v", all)
	}
	if !near(all.Cost, 21) || !near(all.ClusterCost, 21) || all.Days[0].Hours != 0 || !near(all.Days[6].Cost, 10.5) || strings.Join(all.Namespaces, " ") != "search shop" {
		t.Errorf("all: %+v", all)
	}
	if first := all.Rows[0]; first.Kind != costhistory.Free || !near(first.Cost, 8) || !near(first.Units, 3) {
		t.Errorf("the most expensive: %+v", first)
	}

	if all.VolumesFrom != "2030-01-06" || all.volumesLate() || !near(all.Rows[1].VolumesCost, 1.5) || all.Rows[0].VolumesCost != 0 {
		t.Errorf("volumes from %q: %+v", all.VolumesFrom, all.Rows)
	}
	text := spentText(all, "", "$", "")
	wantAll(t, text, "What it went to: room that workloads hold on nodes $10, volumes in use $1.50, volumes no pod uses $1.00, free room on nodes $8.00.\n")
	old := append([]costhistory.Row{{Day: "2030-01-05", Kind: costhistory.Hours, Units: 24}, {Day: "2030-01-05", Kind: costhistory.Workload, Namespace: "shop", Name: "web", Cost: 5}}, rows...)
	wantAll(t, spentText(buildSpent(old, spentFilter{}, now, lastDays(now, 7)), "", "$", ""), "counted with the nodes on the days before 2030-01-06.")
	if n := len(buildSpent(old[:2], spentFilter{}, now, lastDays(now, 7)).VolumesFrom); n != 0 {
		t.Error("volumes were never told apart")
	}

	for _, c := range []struct {
		namespace, find string
		cost            float64
		rows            int
	}{
		{"shop", "", 9, 3},
		{"", "^web", 10, 2},    // both, whatever the case
		{"shop", "^web", 6, 1}, // and only that namespace
		{"", "shop/.*worker", 2, 1},
		{"", "general", 0, 0}, // free room has no workload
		{"none", "", 0, 0},
	} {
		f, err := newSpentFilter(c.namespace, c.find)
		if err != nil {
			t.Fatal(err)
		}
		if s := buildSpent(rows, f, now, lastDays(now, 7)); !near(s.Cost, c.cost) || len(s.Rows) != c.rows || !near(s.ClusterCost, 21) || len(s.Namespaces) != 2 {
			t.Errorf("%q %q: %v in %d rows, want %v in %d", c.namespace, c.find, s.Cost, len(s.Rows), c.cost, c.rows)
		}
	}
	if _, err := newSpentFilter("", "web("); err == nil || !strings.Contains(err.Error(), "missing closing )") {
		t.Errorf("not valid: %v", err)
	}
	if _, err := newSpentFilter("", strings.Repeat("a", spentMaxFind+1)); err == nil {
		t.Error("too long")
	}
}

func TestSpentPeriod(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	rows := append(spentTestRows("2029-12-30"), spentTestRows("2029-12-31")...)
	rows = append(rows, spentTestRows("2030-01-07")...)
	rows = append(rows, costhistory.Row{Day: "2029-12-31", Kind: costhistory.Balancers, Namespace: "shop", Name: "web", Cost: 1, Units: 12},
		costhistory.Row{Day: "2029-12-30", Kind: costhistory.Internet, Namespace: "shop", Name: "web", Cost: 1, Units: 12})
	for _, c := range []struct {
		days             int
		month, day, from string
		to               string
		hours, cost      float64
		running          bool
	}{
		{0, "2029-12", "", "2029-12-01", "2029-12-31", 744, 23, false},
		{0, "2030-01", "", "2030-01-01", "2030-01-07", 156, 10.5, true}, // so far
		{7, "", "2029-12-31", "2029-12-31", "2029-12-31", 24, 11.5, false},
		{0, "", " 2030-01-07 ", "2030-01-07", "2030-01-07", 12, 10.5, true},
		{0, "2028-02", "", "2028-02-01", "2028-02-29", 29 * 24, 0, false},
		{30, "", "", "2029-12-09", "2030-01-07", 29*24 + 12, 33.5, true},
	} {
		p, err := newSpentPeriod(now, c.days, c.month, c.day)
		if err != nil {
			t.Errorf("%+v: %v", c, err)
			continue
		}
		s := buildSpent(rows, spentFilter{}, now, p)
		if s.From != c.from || s.To != c.to || !near(s.Hours, c.hours) || !near(s.Cost, c.cost) || s.Running != c.running || len(s.Days) != int(p.to.Sub(p.from).Hours()/24)+1 {
			t.Errorf("%+v: %+v", c, s)
		}
		if c.month == "2029-12" {
			if len(s.LateFrom) != 1 || s.LateFrom[costhistory.Balancers] != "2029-12-31" {
				t.Errorf("late: %v", s.LateFrom)
			}
			wantAll(t, spentText(s, "", "$", ""), "From 2029-12-01 to 2029-12-31 (UTC) the cluster cost $23", "The first day with a cost of load balancers is 2029-12-31")
		}
	}
	for _, c := range [][3]string{{"0", "", ""}, {"7", "2030-02", ""}, {"7", "", "2030-01-08"}, {"7", "2030-01", "2030-01-01"}, {"7", "Jan", ""}, {"7", "", "Monday"}} {
		if _, err := newSpentPeriod(now, len(c[0])*int(c[0][0]-'0'), c[1], c[2]); err == nil {
			t.Errorf("%v: no error", c)
		}
	}
}

func TestGetCostSpent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := costhistory.NewMemStore(costhistory.DefaultRetention)
	if err := store.Add(time.Now(), spentTestRows(time.Now().UTC().Format(costhistory.DayLayout))); err != nil {
		t.Fatal(err)
	}
	s := &Server{config: &config.Config{}, k8sClient: &kubernetes.Client{}, costHistory: store, costRetention: costhistory.Retention{Age: 4 * 24 * time.Hour, Bytes: 1 << 20}}
	r := gin.New()
	r.GET("/spent", s.getCostSpent)
	get := func(q string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/spent"+q, nil))
		return w
	}
	var got CostSpent
	if w := get("?days=30&namespace=shop&find=web"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !near(got.Cost, 3) || len(got.Days) != 30 || got.Currency != "USD" || got.RetentionDays != 4 || got.FirstDay == "" || got.RetentionBytes != 1<<20 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, q := range []string{"?days=0", "?days=400", "?days=x", "?find=%5B", "?month=2030", "?day=x", "?month=2020-01&day=2020-01-01", "?month=2999-01"} {
		if w := get(q); w.Code != 400 || !strings.Contains(w.Body.String(), "error") {
			t.Errorf("%s: %d %s", q, w.Code, w.Body)
		}
	}
	w := get("?format=csv&namespace=shop")
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 4 || lines[0] != "day,kind,namespace,name,cost,currency,average_units,recorded_hours,volumes_cost,free_cost,source,measured_cost,used_cost" || !strings.HasSuffix(lines[3], ",workload,shop,web,3.000000,USD,2.00,12.0,0.750000,,recorded,,") || !strings.HasSuffix(lines[1], ",12.0,,,recorded,,") ||
		!strings.Contains(w.Header().Get("Content-Disposition"), "attachment; filename=costs-") {
		t.Errorf("csv: %v\n%s", w.Header(), w.Body)
	}
	if w := httptest.NewRecorder(); true {
		r := gin.New()
		r.GET("/spent", (&Server{config: &config.Config{}}).getCostSpent)
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/spent", nil))
		if w.Code != 503 {
			t.Errorf("without a cluster: %d", w.Code)
		}
	}

	text, err := s.mcpSpent(explainCostsArgs{Find: "^web"})
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text, `the workloads that match "^web" cost $5.00, 48% of the $10 of the whole cluster`, "nothing is added for the others", "only keeps 4 days (COST_HISTORY_RETENTION)", "- shop: $3.00", "- shop/web: $3.00", "not a rate per month", "/cluster/spend?days=7&find=%5Eweb")
	if w := get("?find=web-7d9c5f6b8-x2x4z&namespace=shop"); json.Unmarshal(w.Body.Bytes(), &got) != nil || !near(got.Cost, 3) || got.PodOf != "shop/web" {
		t.Errorf("by the name of a pod: %s", w.Body)
	}
	text, _ = s.mcpSpent(explainCostsArgs{Find: "shop/web-7d9c5f6b8-x2x4z"})
	wantAll(t, text, "shop/web, the workload of the pod shop/web-7d9c5f6b8-x2x4z, with all its pods, cost $3.00")
	text, _ = s.mcpSpent(explainCostsArgs{Days: 30, Namespace: "none"})
	wantAll(t, text, "namespace none cost $0.00", "Nothing with a cost matches")
	today := time.Now().UTC().Format(costhistory.DayLayout)
	text, _ = s.mcpExplainCosts(context.Background(), explainCostsArgs{Day: today})
	wantAll(t, text, "On "+today+" (UTC, today so far included) the cluster cost", "/cluster/spend?day="+today)
	text, _ = s.mcpExplainCosts(context.Background(), explainCostsArgs{Month: today[:7]})
	wantAll(t, text, "/cluster/spend?month="+today[:7])
	for _, in := range []explainCostsArgs{{Days: 999}, {Find: "("}, {Month: "2999-01"}} {
		if _, err := s.mcpSpent(in); err == nil {
			t.Errorf("%+v: no error", in)
		}
	}
	if text := spentText(buildSpent(nil, spentFilter{}, time.Now(), lastDays(time.Now(), 7)), "", "$", ""); !strings.Contains(text, "Nothing was recorded") {
		t.Errorf("without a history: %s", text)
	}
}

// The free room goes to the workloads by what they held on nodes, without their
// volumes, and nothing is lost or counted twice.
func TestShareFree(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	rows := append(spentTestRows("2030-01-06"), spentTestRows("2030-01-07")...)
	rows = append(rows, costhistory.Row{Day: "2030-01-05", Kind: costhistory.Free, Name: "general", Cost: 2, Units: 12}) // nobody to share it
	shared := shareFree(rows)
	s := buildSpent(shared, spentFilter{}, now, lastDays(now, 7))
	if !near(s.Cost, 23) || !near(s.ClusterCost, 23) {
		t.Errorf("cost %v of %v, want 23", s.Cost, s.ClusterCost)
	}
	for _, r := range s.Rows {
		switch r.Name {
		case "web": // 2.25 of the 5.25 on nodes, each day
			if want := 2 * 4 * 2.25 / 5.25; !near(r.FreeCost, want) || !near(r.Cost, 6+want) || !near(r.VolumesCost, 1.5) {
				t.Errorf("web %+v, want %v of free room", r, want)
			}
		case "general":
			if !near(r.Cost, 2) {
				t.Errorf("free room %+v, want only that of the day without workloads", r)
			}
		}
	}
	f, _ := newSpentFilter("shop", "")
	s = buildSpent(shared, f, now, lastDays(now, 7))
	if want := 2 * (4.5 + 4*3.25/5.25); !near(s.Cost, want) {
		t.Errorf("shop %v, want %v", s.Cost, want)
	}
	s.FreeShared = true
	wantAll(t, spentText(s, "namespace shop", "$", ""), "free room on nodes $4.95", "shared over the whole cluster")
	var b strings.Builder
	if err := spentCSV(&b, shareFree(spentTestRows("2030-01-06")), f, "USD"); err != nil {
		t.Fatal(err)
	}
	wantAll(t, b.String(), "volumes_cost,free_cost,source,measured_cost,used_cost\n", "workload,shop,web,4.714286,USD,2.00,12.0,0.750000,1.714286,recorded,,\n")
	if strings.Contains(b.String(), sharedRoom) {
		t.Errorf("rows that are no cost: %s", b.String())
	}
}

// Each pool is paid by what ran on it. An idle one with only a DaemonSet is
// shared over the cluster, and so is a day that does not say the pools.
func TestShareFreeByPool(t *testing.T) {
	agent := costPod("system", "agent", 0.1, 1, nil)
	agent.WorkloadType = daemonSet
	batch, groups := costNode("batch", 730, costPod("shop", "report", 1, 10, nil), agent), costNode("", 730, costPod("shop", "web", 2, 20, nil))
	groups.NodeGroup = "old/one"
	idle := costNode("idle", 730, agent)
	r := buildCosts([]TopologyNode{costNode("general", 730, costPod("shop", "web", 7.5, 75, nil)), batch, groups, idle}, nil)
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	rows := costRows(r, now, time.Hour)
	old := slices.DeleteFunc(costRows(r, now.AddDate(0, 0, -1), time.Hour), func(r costhistory.Row) bool {
		return r.Kind == costhistory.Room || r.Kind == costhistory.Held
	})
	get := func(rows []costhistory.Row) (*CostSpent, map[string]float64) {
		s := buildSpent(shareFree(rows), spentFilter{}, now, lastDays(now, 7))
		s.FreeShared = true
		free := map[string]float64{}
		for _, r := range s.Rows {
			free[r.Name] = r.FreeCost
		}
		if want := 4.0 * s.RecordedHours; !near(s.Cost, want) || free["idle"] != 0 {
			t.Errorf("cost %v, want %v: %+v", s.Cost, want, s.Rows)
		}
		return s, free
	}
	held := 0.75 + 0.1 + 0.01 + 0.2 + 0.01
	s, free := get(rows)
	for name, want := range map[string]float64{"web": 0.25 + 0.8 + 0.99*0.95/held, "report": 0.89 + 0.99*0.1/held, "agent": 0.99 * 0.02 / held} {
		if !near(free[name], want) {
			t.Errorf("%s pays %v of free room, want %v", name, free[name], want)
		}
	}
	if text := spentText(s, "", "$", ""); !strings.Contains(text, "shared inside each NodePool") || strings.Contains(text, "Before 2030") {
		t.Error(text)
	}
	if _, free = get(old); !near(free["web"], (4-held)*0.95/held) {
		t.Errorf("web before the pools were recorded: %v", free)
	}
	s, _ = get(append(old, rows...))
	wantAll(t, spentText(s, "", "$", ""), "Before 2030-01-07 all of it is")
}
