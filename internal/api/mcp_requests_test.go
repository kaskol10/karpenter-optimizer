package api

import (
	"fmt"
	"strings"
	"testing"
)

func TestRightSizeTextMemoryLimit(t *testing.T) {
	limit := ResourceFit{Request: 1, Limit: 1, Used: 0.99, Suggested: 1}
	text := rightSizeText(&RequestReport{Days: 7, Workloads: []WorkloadFit{
		{Namespace: "data", Name: "big", Pods: 1, Raise: true, MemoryChange: 8, Containers: []ContainerFit{{Name: "db", Memory: ResourceFit{Request: 1, Limit: 9, Used: 8.9, Suggested: 9}, NearLimit: true}}},
		{Namespace: "shop", Name: "agent", Pods: 1, Raise: true, Containers: []ContainerFit{{Name: "app", Memory: limit, OOMKilled: true, NearLimit: true}, {Name: "side"}}},
	}}, "", "", "$", noLink)
	wantAll(t, text, "app: it ran out of memory with a limit of 1024Mi, so what it needs is not known: raise the limit first", "its memory came to 9114Mi of its limit of 9216Mi, part of which can be file cache")
	if strings.Index(text, "shop/agent") > strings.Index(text, "data/big") {
		t.Errorf("what ran out of memory is not first:\n%s", text)
	}
}

func TestRightSizeText(t *testing.T) {
	r := &RequestReport{
		Days: 5, Fitting: 4, TooNew: 1,
		Workloads: []WorkloadFit{
			{Namespace: "shop", Name: "web", Pods: 2, Lower: true, RoomPerMonth: 12, Containers: []ContainerFit{
				{Name: "app", CPU: ResourceFit{Request: 1, Used: 0.2, Suggested: 0.24}, Memory: ResourceFit{Request: 4, Used: 3.5, Suggested: 4}, OOMKilled: true},
				{Name: "proxy", CPU: ResourceFit{Request: 0.1, Used: 0.1, Suggested: 0.1}},
			}},
			{Namespace: "data", Name: "db", Pods: 1, Raise: true, MemoryChange: 1.25, Containers: []ContainerFit{{Name: "db", Memory: ResourceFit{Used: 1, Suggested: 1.25}}}},
			{Namespace: "data", Name: "index", Pods: 1, Raise: true, CPUChange: 1, Containers: []ContainerFit{{Name: "index", CPU: ResourceFit{Request: 1, Used: 1.6, Suggested: 2}}}},
		},
		SpareNow: NodesToSpare{Nodes: 1, CostPerMonth: 50}, SpareAfter: NodesToSpare{Nodes: 2, CostPerMonth: 90},
	}
	text := rightSizeText(r, "", "", "$", noLink)
	wantAll(t, text, "From 5 whole days", "less than a week", "1 ask for more than they need, 2 only for too little, 4 for about what they need, and 1 have no whole day",
		"- shop/web, 2 pods, gives back room worth $12 a month\n  app: cpu request 1000m to 240m (used 200m), it ran out of memory",
		"largest gap:\n- data/index, 1 pod\n  index: cpu request 1000m to 2000m (used 1600m)\n- data/db, 1 pod\n  db: memory request none to 1280Mi (used 1024Mi)\n", "1 more node could go, for about $40 a month", "/optimize/requests")
	if strings.Contains(text, "proxy") {
		t.Errorf("names a container that is fine:\n%s", text)
	}

	r.Less, r.More = RequestSum{CPU: 1.52, Memory: 0.5}, RequestSum{CPU: 1, Memory: 1.25}
	wantAll(t, rightSizeText(r, "", "", "$", noLink), "take 1.5 cores and 0.5 GiB from containers that request too much, and give 1.0 cores and 1.2 GiB to those that request too little")

	r.Days, r.SpareAfter = 7, r.SpareNow
	text = rightSizeText(r, "data", "", "$", noLink)
	wantAll(t, text, "data/db", "no more nodes could go")
	if strings.Contains(text, "shop") || strings.Contains(text, "less than a week") {
		t.Errorf("only data was asked for:\n%s", text)
	}
	wantAll(t, rightSizeText(r, "shop", "nope", "$", noLink), "Nothing to change was found for shop/nope", "Namespaces with something to change: data, shop.")

	r.SpareAfter, r.NewNodes = NodesToSpare{}, 2
	wantAll(t, rightSizeText(r, "", "", "$", noLink), "started in the last 24 hours are left out of the nodes that could go, as they may leave by themselves: 2.", "the pods of 1 node fit on the others, but with requests that fit the measured use no node could go")

	for i := range mcpMaxLines + 1 {
		r.Workloads = append(r.Workloads, WorkloadFit{Namespace: "many", Name: fmt.Sprint(i), Raise: true})
	}
	wantAll(t, rightSizeText(r, "many", "", "$", noLink), "...and 1 workload more")

	text = rightSizeText(&RequestReport{Loading: true, Notes: []string{"A note."}}, "", "", "$", noLink)
	wantAll(t, text, "still being read", "A note.", "no whole day of measured use")
}

func TestRightSizeTextNamesAlikeOnce(t *testing.T) {
	api := func(namespace string, request, used, suggested, room float64) WorkloadFit {
		return WorkloadFit{Namespace: namespace, Name: "api", Type: "deployment", Pods: 1, Lower: true, RoomPerMonth: room,
			Containers: []ContainerFit{{Name: "app", CPU: ResourceFit{Request: request, Used: used, Suggested: suggested}}}}
	}
	db := WorkloadFit{Namespace: "data", Name: "db", Pods: 1, Lower: true, RoomPerMonth: 20, Containers: []ContainerFit{{Name: "db", CPU: ResourceFit{Request: 1, Used: 0.1, Suggested: 0.12}}}}
	r := &RequestReport{Days: 7, Workloads: []WorkloadFit{db, api("team-red", 1, 0.1, 0.12, 15), api("team-blue", 1, 0.2, 0.24, 14), api("team-old", 2, 0.2, 0.24, 9)}}
	text := rightSizeText(r, "", "", "$", noLink)
	wantAll(t, text, "4 ask for more than they need",
		"room first:\n- api, the same in 2 namespaces (team-red, team-blue), 2 pods, gives back room worth up to $29 a month\n  app: cpu request 1000m to 240m (used 200m)\n- data/db, 1 pod",
		"- team-old/api, 1 pod", "fits the one that uses the most")
	if got := r.Workloads[1].Containers[0].CPU.Suggested; got != 0.12 {
		t.Errorf("the shared report was changed: %v", got)
	}
	if text := rightSizeText(r, "team-red", "", "$", noLink); strings.Contains(text, "the same in") {
		t.Errorf("one namespace has nothing alike:\n%s", text)
	}
}
