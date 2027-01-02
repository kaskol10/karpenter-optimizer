package api

import (
	"testing"

	"github.com/karpenter-optimizer/internal/costhistory"
)

func TestSpentForPod(t *testing.T) {
	t.Parallel()
	row := func(namespace, name string) costhistory.Row {
		return costhistory.Row{Day: "2030-01-02", Kind: costhistory.Workload, Namespace: namespace, Name: name, Cost: 1}
	}
	rows := []costhistory.Row{row("shop", "web"), row("shop", "web-index"), row("search", "web"), row("shop", "agent"), row("shop", "db"), row("shop", "report"), row("data", "pg-1"), row("data", "pg")}
	for find, want := range map[string]string{
		"web-7d9c5f6b8-x2x4z":        "search/web, shop/web",
		" Shop/web-7d9c5f6b8-x2x4z ": "shop/web",
		"web-index-7d9c5f6b8-x2x4z":  "shop/web-index",
		"web-index-x2x4z":            "shop/web-index",
		"agent-x2x4z":                "shop/agent",
		"db-0":                       "shop/db",
		"report-29384756-x2x4z":      "shop/report",
		"pg-1":                       "", // has costs of its own
		"web":                        "",
		"gone-7d9c5f6b8-x2x4z":       "",
		"other/web-7d9c5f6b8-x2x4z":  "",
		"^web-7d9c5f6b8-x2x4z$":      "",
	} {
		f, err := newSpentFilter("", find)
		if err != nil {
			t.Fatal(err)
		}
		of, got := f.forPod(rows, find)
		if got != want {
			t.Errorf("%q = %q, want %q", find, got, want)
		}
		if (got == "") != (of.find == f.find) {
			t.Errorf("%q: the filter changed: %v", find, of.find)
		}
	}
	f, _ := newSpentFilter("search", "web-7d9c5f6b8-x2x4z")
	of, got := f.forPod(rows, "web-7d9c5f6b8-x2x4z")
	if got != "search/web" || of.has(row("shop", "web")) || of.has(row("search", "web-index")) || !of.has(row("search", "web")) {
		t.Errorf("in a namespace: %q, %+v", got, of)
	}
	if _, got := (spentFilter{}).forPod(rows, ""); got != "" {
		t.Errorf("without a find: %q", got)
	}
}
