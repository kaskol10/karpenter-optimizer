package api

import (
	"strings"
	"testing"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

func TestWhyPending(t *testing.T) {
	image := func(message string) kubernetes.PendingPod {
		return kubernetes.PendingPod{Reason: "ImagePullBackOff", Image: "registry.example/team/web:1.2@sha256:abc", Message: message}
	}
	held := kubernetes.HeldVolume{Claim: "cache", Pod: "cache-old", NodeName: "n1"}
	older, leaving := held, held
	older.SameWorkload, leaving.Leaving = true, true
	for want, p := range map[string]kubernetes.PendingPod{
		"image web:1.2 is not built for the CPU of its node (arm64). Build it for arm64 too": image(`Back-off pulling image "x": ErrImagePull: rpc error: code = NotFound desc = no match for platform in manifest: not found`),
		"the registry has no image web:1.2":                                                  image("ErrImagePull: code = NotFound desc = web:1.2: not found"),
		"the registry does not give image web:1.2: no access, or no such image":              image("pull access denied, repository does not exist or may require authorization"),
		"the registry limits how often image web:1.2 can be pulled":                          image("toomanyrequests: slow down"),
		"the registry of image web:1.2 does not answer":                                      image("dial tcp: lookup registry.example: no such host"),
		"image web:1.2 cannot be pulled: disk is on fire":                                    image("Back-off: ErrImagePull: disk is  on fire."),
		"image web:1.2 cannot be pulled":                                                     image(`Back-off pulling image "x"`),
		"its image cannot be pulled":                                                         {Reason: "ErrImagePull"},
		`secret "keys" not found`:                                                            {Reason: "CreateContainerConfigError", Message: `secret "keys" not found`},
		"pod cache-old uses it on node n1":                                                   {HeldVolume: &held},
		"pod cache-old uses it on node n1, which is stopping":                                {HeldVolume: &leaving},
		"the update cannot finish. The update strategy Recreate stops the old pod first":     {HeldVolume: &older},
		strings.Repeat("x", maxWhy) + "…":                                                    {Message: strings.Repeat("x", 500)},
	} {
		if got := whyPending(p, "arm64"); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := whyPending(image("no matching manifest for linux"), ""); got != "image web:1.2 is not built for the CPU of its node" {
		t.Errorf("node not known: %q", got)
	}
}

func TestPendingEvidence(t *testing.T) {
	var pods []kubernetes.PendingPod
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		pods = append(pods, kubernetes.PendingPod{Namespace: "shop", Name: n})
	}
	if got := pendingEvidence(pods, nil); len(got) != 1 || got[0] != "shop/a, shop/b, shop/c, shop/d, shop/e and 2 more." {
		t.Errorf("no reason known: %q", got)
	}
	pods[1].Message = "it is late."
	got := pendingEvidence(pods, nil)
	if len(got) != maxNames+1 || got[0] != "shop/a: no reason given." || got[1] != "shop/b: it is late." || got[maxNames] != "And 2 more." {
		t.Errorf("one reason known: %q", got)
	}
}
