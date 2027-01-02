package api

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/karpenter-optimizer/internal/costhistory"
)

// podShapes are the names Kubernetes gives to pods: of a DaemonSet or a Job, of
// a Deployment or a CronJob, and of a StatefulSet; the last is a Job with a hash
// for a name, which joinMadeUp joins with others. What is in parentheses can be
// the name of the workload; the longest comes first, as web-index-x2x4z is of
// web-index and not of web.
var podShapes = []*regexp.Regexp{
	regexp.MustCompile(`^(.+)-[bcdfghjklmnpqrstvwxz2456789]{5}$`),
	regexp.MustCompile(`^(.+)-[a-z0-9]{5,10}-[bcdfghjklmnpqrstvwxz2456789]{5}$`),
	regexp.MustCompile(`^(.+)-\d{1,4}$`),
	regexp.MustCompile(`^(.+)-[bcdfghjklmnpqrstvwxz2456789]{8,10}$`),
}

// forPod is for a find that is the name of a pod, such as web-7d9c5-x2x4z or
// shop/web-7d9c5-x2x4z: costs are kept by workload, so nothing matches it. It
// returns the filter for its workload, and the name of that, or f as it is and
// "". A find that matches something is never changed.
func (f spentFilter) forPod(rows []costhistory.Row, find string) (spentFilter, string) {
	if f.find == nil || slices.ContainsFunc(rows, func(r costhistory.Row) bool { return isCost(r) && f.has(r) }) {
		return f, ""
	}
	namespace, pod, ok := strings.Cut(strings.ToLower(strings.TrimSpace(find)), "/")
	if !ok {
		namespace, pod = "", namespace
	}
	for _, shape := range podShapes {
		m := shape.FindStringSubmatch(pod)
		if m == nil {
			continue
		}
		of := spentFilter{namespace: f.namespace, find: regexp.MustCompile("^[^/]+/" + regexp.QuoteMeta(m[1]) + "$")}
		if namespace != "" {
			of.find = regexp.MustCompile("^" + regexp.QuoteMeta(namespace) + "/" + regexp.QuoteMeta(m[1]) + "$")
		}
		in := map[string]bool{}
		for _, r := range rows {
			if r.Kind == costhistory.Workload && of.has(r) {
				in[r.Namespace] = true
			}
		}
		if len(in) > 0 {
			names := make([]string, 0, len(in))
			for ns := range in {
				names = append(names, ns+"/"+m[1])
			}
			sort.Strings(names)
			return of, strings.Join(names, ", ")
		}
	}
	return f, ""
}
