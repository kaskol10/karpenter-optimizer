package api

import (
	"fmt"
	"strings"

	"github.com/karpenter-optimizer/internal/kubernetes"
)

const maxWhy = 200 // characters of a message that is passed on as it is

// pendingEvidence says for each pod why it does not start, as far as that is
// known. Without any reason it is the list of the pods.
func pendingEvidence(pods []kubernetes.PendingPod, arch map[string]string) []string {
	var out []string
	known := false
	for i, p := range pods {
		if i == maxNames {
			out = append(out, fmt.Sprintf("And %d more.", len(pods)-maxNames))
			break
		}
		why := whyPending(p, arch[p.NodeName])
		known = known || why != ""
		if why == "" {
			why = "no reason given"
		}
		out = append(out, fmt.Sprintf("%s/%s: %s.", p.Namespace, p.Name, why))
	}
	if known {
		return out
	}
	list := make([]string, len(pods))
	for i, p := range pods {
		list[i] = p.Namespace + "/" + p.Name
	}
	return []string{names(list) + "."}
}

// whyPending puts in plain words why a pod does not start on its node.
func whyPending(p kubernetes.PendingPod, arch string) string {
	if v := p.HeldVolume; v != nil {
		why := fmt.Sprintf("its volume %s can be on one node at a time, and pod %s uses it on node %s", v.Claim, v.Pod, shortNode(v.NodeName))
		switch {
		case v.Leaving:
			return why + ", which is stopping"
		case v.SameWorkload:
			return why + ". That is an older pod of the same workload, and it only stops once the new one runs: the update cannot finish. The update strategy Recreate stops the old pod first"
		}
		return why
	}
	if p.Reason == "ImagePullBackOff" || p.Reason == "ErrImagePull" || p.Reason == "InvalidImageName" {
		return whyNoImage(p, arch)
	}
	return shorten(p.Message)
}

func whyNoImage(p kubernetes.PendingPod, arch string) string {
	image := p.Image
	if i := strings.LastIndex(image, "/"); i >= 0 {
		image = image[i+1:] // the registry is long, and the same for most
	}
	image, _, _ = strings.Cut(image, "@")
	if image == "" {
		image = "its image"
	} else {
		image = "image " + image
	}
	message := strings.ToLower(p.Message)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(message, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("no match for platform", "no matching manifest"):
		if arch == "" {
			return image + " is not built for the CPU of its node"
		}
		return fmt.Sprintf("%s is not built for the CPU of its node (%s). Build it for %s too, or let the pod only run on nodes it is built for (kubernetes.io/arch)", image, arch, arch)
	case has("toomanyrequests", "429 "):
		return "the registry limits how often " + image + " can be pulled"
	case has("unauthorized", "authorization failed", "denied", "forbidden", "no basic auth"):
		return "the registry does not give " + image + ": no access, or no such image"
	case has("not found", "notfound", "manifest unknown"):
		return "the registry has no " + image
	case has("no such host", "i/o timeout", "connection refused", "deadline exceeded"):
		return "the registry of " + image + " does not answer"
	}
	// Older versions of Kubernetes only say that they wait to try again.
	if _, cause, ok := strings.Cut(p.Message, "ErrImagePull: "); ok {
		return image + " cannot be pulled: " + shorten(cause)
	}
	return image + " cannot be pulled"
}

func shorten(s string) string {
	s = strings.TrimRight(strings.Join(strings.Fields(s), " "), ".")
	if r := []rune(s); len(r) > maxWhy {
		return string(r[:maxWhy]) + "…"
	}
	return s
}
