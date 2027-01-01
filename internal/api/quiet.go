package api

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"
)

const (
	trafficTTL     = time.Hour
	trafficRetry   = 5 * time.Minute
	trafficTimeout = 2 * time.Minute

	// quietBytes is what a pod may receive in a day and still count as quiet:
	// a health check every ten seconds alone makes 5 to 10 MB.
	quietBytes = 10e6
	// quietCores: a pod without traffic that works more has a job to do.
	quietCores = 0.02
	quietDays  = 3 // whole days needed to say it
	quietPart  = "workloads without traffic"

	// askedAgain is why something is missing just after a start, when everything
	// is asked at once and a small Prometheus cannot keep up.
	askedAgain = "Prometheus did not answer, and is asked again in a minute"
)

// QuietTime says that the pods of a workload hardly got any traffic.
type QuietTime struct {
	Days int `json:"days"` // whole days read, the fewest of its pods
	// MBPerDay is what its busiest pod received on its busiest day.
	MBPerDay float64 `json:"mbPerDay"`
}

type trafficReader interface {
	Traffic(context.Context) (map[string][]float64, error)
}

// trafficHistory reads what pods received over days in the background.
type trafficHistory struct {
	reader trafficReader

	mu      sync.Mutex
	pods    map[string][]float64 // see usage.Prometheus.Traffic
	next    time.Time            // when to read again
	running bool
	err     error
}

// get returns what is known now, nil before the first reading, and starts
// reading when that is old.
func (h *trafficHistory) get(now time.Time) (pods map[string][]float64, loading bool, err error) {
	if h == nil {
		return nil, false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running && !now.Before(h.next) {
		h.running = true
		go h.read()
	}
	return h.pods, h.pods == nil && h.err == nil, h.err
}

func (h *trafficHistory) read() {
	ctx, cancel := context.WithTimeout(context.Background(), trafficTimeout)
	defer cancel()
	pods, err := h.reader.Traffic(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running, h.err, h.next = false, err, time.Now().Add(trafficTTL)
	if err != nil {
		log.Printf("savings: the traffic of pods could not be read: %v", err)
		h.next = time.Now().Add(trafficRetry) // the days read before still hold
		if h.pods == nil {
			h.next = time.Now().Add(firstRetry)
		}
		return
	}
	h.pods = pods
}

// attachQuiet marks the workloads whose pods all hardly received anything and
// hardly worked on each of the last days. DaemonSets and jobs are left out, as
// is kube-system: they are not there for traffic.
func attachQuiet(r *CostReport, nodes []TopologyNode, pods map[string][]float64) {
	if len(pods) == 0 {
		return
	}
	quiet := map[string]*QuietTime{} // nil once a pod is not
	for i := range nodes {
		for _, p := range nodes[i].Pods {
			name := p.WorkloadName
			if name == "" {
				name = p.Name
			}
			key := p.Namespace + "/" + name
			q, seen := quiet[key]
			if seen && q == nil {
				continue
			}
			days := pods[p.Namespace+"/"+p.Name]
			if len(days) < quietDays || p.Usage == nil || p.Usage.CPUCores >= quietCores || p.Namespace == "kube-system" ||
				p.WorkloadType == "daemonset" || p.WorkloadType == "job" {
				quiet[key] = nil
				continue
			}
			if q == nil {
				q = &QuietTime{Days: len(days)}
			}
			q.Days = min(q.Days, len(days))
			for _, bytes := range days {
				q.MBPerDay = max(q.MBPerDay, bytes/1e6)
			}
			if q.MBPerDay > quietBytes/1e6 {
				q = nil
			}
			quiet[key] = q
		}
	}
	for i := range r.Namespaces {
		ns := &r.Namespaces[i]
		for j := range ns.Workloads {
			ns.Workloads[j].Quiet = quiet[ns.Name+"/"+ns.Workloads[j].Name]
		}
	}
}

// quietSaving is what goes when the workloads without traffic do: nodes that
// are there for them, and their volumes. That is less than what they hold, which
// it says too: the rest is only room for other pods.
func quietSaving(r *CostReport, symbol string) Saving {
	type one struct {
		name string
		cost float64
	}
	var list []one
	held, volumes, days := 0.0, 0.0, 0
	for _, ns := range r.Namespaces {
		for _, w := range ns.Workloads {
			if w.Quiet == nil || w.CostPerMonth <= 0 {
				continue
			}
			if len(list) == 0 || w.Quiet.Days < days {
				days = w.Quiet.Days
			}
			list = append(list, one{ns.Name + "/" + w.Name, w.CostPerMonth})
			held += w.CostPerMonth
			volumes += w.StoragePerMonth
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].cost > list[j].cost })
	title, they := "1 workload hardly gets any traffic", "It holds"
	if len(list) != 1 {
		title, they = count(len(list), "workload")+" hardly get any traffic", "They hold"
	}
	worth, less := held, fmt.Sprintf("%s %s%s of the cluster. Nodes cost less only when what stops leaves one empty, or a smaller one is enough.", they, symbol, amount(held))
	if r.keepsKnown {
		worth, less = volumes, "stopping them only makes room for other pods: no node could go today"
		if r.Spare != nil {
			less += ", other than " + count(r.Spare.Nodes, "node") + " that could go already when no job runs"
		}
		if k := r.quietKeeps; k != nil {
			worth += k.CostPerMonth
			less = fmt.Sprintf("without them %s could go today, for %s%s", count(k.Nodes, "node"), symbol, amount(k.CostPerMonth))
		}
		less = fmt.Sprintf("%s %s%s of the cluster, but %s.", they, symbol, amount(held), less)
		if volumes >= minSaving {
			less += fmt.Sprintf(" Deleting their volumes saves %s%s.", symbol, amount(volumes))
		}
	}
	var top []string
	for _, w := range list[:min(len(list), 3)] {
		top = append(top, fmt.Sprintf("%s (%s%s)", w.name, symbol, amount(w.cost)))
	}
	mind := []string{less, fmt.Sprintf("Each pod received at most %.0f MB a day over %s or more, about what health checks alone make, and hardly used the CPU.", quietBytes/1e6, count(days, "day"))}
	if len(list) > 1 {
		mind = append(mind, "Cost the most: "+names(top)+".")
	}
	return Saving{
		Kind: "quiet-workloads", Title: title, PerMonth: worth, UpTo: true,
		How:    "Ask who needs them. Stop the ones nobody does, or run them only in working hours.",
		Mind:   append(mind, "A tool opened now and then, a standby and a webhook look the same, and so does everything in a week of holidays."),
		Action: "See the workloads", Path: pathTo("/cluster/workloads", "show", "quiet"),
	}
}
