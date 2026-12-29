package kubernetes

import "testing"

func TestNodeGroup(t *testing.T) {
	for _, l := range nodeGroupLabels {
		if got := nodeGroup(map[string]string{l: "workers"}); got != "workers" {
			t.Errorf("%s = %q", l, got)
		}
		if got := nodeGroup(map[string]string{l: "workers", "karpenter.sh/nodepool": "web"}); got != "" {
			t.Errorf("%s on a Karpenter node = %q", l, got)
		}
	}
	if got := nodeGroup(nil); got != "" {
		t.Errorf("no labels = %q", got)
	}
}
