package api

import (
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/costhistory"
	"github.com/karpenter-optimizer/internal/kubernetes"
	"github.com/karpenter-optimizer/internal/llmhealth"
	"github.com/karpenter-optimizer/internal/usage"
)

func TestListStopped(t *testing.T) {
	t.Parallel()
	of := func(model string, requests float64, pods ...string) usage.ModelTokens {
		return usage.ModelTokens{Namespace: "llm", Model: model, Days: 3, ReplicaHours: 30, Requests: requests, InputTokens: requests * 1000, OutputTokens: requests * 10, Counted: true, Pods: pods}
	}
	brief := of("brief", 1, "brief-5f6d-aaaaa")
	brief.ReplicaHours = 0.5
	uncounted := of("uncounted", 0, "other-5f6d-aaaaa")
	uncounted.Counted = false
	tokens := []usage.ModelTokens{
		of("small", 0, "small-5f6d-aaaaa"), of("big", 200, "big-chat-5f6d-aaaaa", "big-chat-7c8d-bbbbb"), of("runs", 5, "runs-5f6d-aaaaa"),
		of("old", 1, "swap-5f6d-aaaaa"), of("new", 1, "swap-7c8d-bbbbb"), brief, uncounted,
	}
	row := func(day, namespace, name string, cost float64) costhistory.Row {
		return costhistory.Row{Day: day, Kind: costhistory.Workload, Namespace: namespace, Name: name, Cost: cost}
	}
	rows := []costhistory.Row{
		row("2030-01-02", "llm", "big-chat", 40), row("2030-01-03", "llm", "big-chat", 50), row("2030-01-03", "llm", "big", 1), row("2030-01-02", "shop", "big-chat", 7),
		row("2030-01-02", "llm", "small", 12), row("2030-01-02", "llm", "swap", 30), {Day: "2030-01-01", Kind: costhistory.Storage, Namespace: "llm", Name: "small", Units: 3},
	}
	got := listStopped(tokens, []llmhealth.PodHealth{{Namespace: "llm", Name: "runs-5f6d-ccccc", Model: "runs"}}, rows, "USD")
	var names []string
	for _, m := range got {
		names = append(names, m.Model)
	}
	if strings.Join(names, " ") != "big small old new uncounted" {
		t.Fatalf("models = %v", names)
	}
	if big := got[0]; big.Cost != 90 || big.CostSince != "2030-01-02" || big.Currency != "USD" || len(big.Workloads) != 1 || big.Workloads[0] != "big-chat" {
		t.Errorf("big = %+v", big)
	}
	if old := got[2]; old.Cost != 0 || old.CostSince != "" || old.Workloads[0] != "swap" {
		t.Errorf("old = %+v; its workload served another model too, so the cost is not its own", old)
	}
	text := stoppedText(got, "$", "")
	wantAll(t, text, "in the last 7 days", "- big (llm/big-chat): 200 requests, 200 thousand input and 2000 output tokens in 30 replica hours on 3 days, cost about $90.00 since 2030-01-02\n",
		"- old (llm/swap): 1 request, ", "- small (llm/small): no request in 30 replica hours on 3 days, cost about $12.00 since", "- uncounted: requests not counted in 30 replica hours on 3 days\n")
	if stoppedText(got, "$", "nope") != "" || !strings.Contains(stoppedText(got, "$", "BIG-chat"), "- big ") {
		t.Error("the filter")
	}
}

func TestStoppedModels(t *testing.T) {
	t.Parallel()
	s := mcpTestServer(t)
	s.modelTokens = &modelTokenHistory{reader: fakeModelTokens{}, running: true}
	if models, loading := s.stoppedModels(nil, nil); len(models) != 0 || loading {
		t.Error("a cluster without model servers has nothing to load")
	}
	waiting := []kubernetes.WaitingLLMPod{{Namespace: "llm", Name: "big-5f6d-aaaaa", NoNode: true}}
	if _, loading := s.stoppedModels(nil, waiting); !loading {
		t.Error("the first reading must say it is loading")
	}
	s.modelTokens.load()
	if models, loading := s.stoppedModels(nil, waiting); len(models) != 1 || loading || models[0].Cost != 0 {
		t.Errorf("after reading: %+v, loading %v", models, loading)
	}
}
