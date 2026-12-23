package api

import (
	"testing"
	"time"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestNotReadyNodesSkipsJoiningNodes(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(ago time.Duration) *kubernetes.NodeNotReady {
		return &kubernetes.NodeNotReady{Since: now.Add(-ago).Format(time.RFC3339), Reason: "NodeStatusUnknown"}
	}
	got := notReadyNodes([]kubernetes.NodeInfo{
		{Name: "ready"},
		{Name: "joining", NotReady: at(30 * time.Second)},
		{Name: "recent", NotReady: at(5 * time.Minute)},
		{Name: "long", NodePool: "default", NotReady: at(4 * time.Hour)},
	}, now)
	if len(got) != 2 || got[0].Name != "long" || got[0].NodePool != "default" || got[1].Name != "recent" {
		t.Errorf("notReadyNodes = %+v, want long then recent", got)
	}
}
