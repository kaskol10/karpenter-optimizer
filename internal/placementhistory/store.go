// Package placementhistory keeps where every pod ran over the last day, so
// the Topology tab can replay it ("what changed at 03:00?") and compare two
// moments.
//
// Each sample is a Snapshot of nodes and pods. To keep memory flat, the
// store saves a full keyframe every KeyEvery samples and only the changes
// (delta) in between; a cluster where little moves costs little. A moment is
// rebuilt from the keyframe before it plus the deltas up to it. Node
// launches, terminations and pod moves are derived by diffing consecutive
// samples, so they need no extra API calls.
package placementhistory

import (
	"sort"
	"sync"
	"time"
)

// GPUDevice is one physical GPU slice placed on a pod (HAMi placement).
type GPUDevice struct {
	UUID      string `json:"uuid,omitempty"`
	Model     string `json:"model,omitempty"`
	Index     int    `json:"index"`
	MemoryMiB int    `json:"memoryMiB,omitempty"`
}

// Pod is a pod's placement and requests at one moment.
type Pod struct {
	Namespace    string      `json:"namespace"`
	Name         string      `json:"name"`
	Node         string      `json:"node"`
	WorkloadName string      `json:"workloadName,omitempty"`
	WorkloadType string      `json:"workloadType,omitempty"`
	QOSClass     string      `json:"qosClass,omitempty"`
	CPUCores     float64     `json:"cpuCores"`
	MemoryGiB    float64     `json:"memoryGiB"`
	GPU          float64     `json:"gpu,omitempty"`
	GPUMemMiB    float64     `json:"gpuMemMiB,omitempty"`
	GPUDevices   []GPUDevice `json:"gpuDevices,omitempty"`
}

// Key is the pod's "namespace/name".
func (p Pod) Key() string { return p.Namespace + "/" + p.Name }

// Node is a node's identity, capacity and requested totals at one moment.
// DisruptionReason is the latest Karpenter disruption event seen on it (e.g.
// "Underutilized"), carried into its termination event.
type Node struct {
	Name               string  `json:"name,omitempty"`
	NodePool           string  `json:"nodePool,omitempty"`
	NodeGroup          string  `json:"nodeGroup,omitempty"`
	Zone               string  `json:"zone,omitempty"`
	InstanceType       string  `json:"instanceType,omitempty"`
	CapacityType       string  `json:"capacityType,omitempty"`
	Architecture       string  `json:"arch,omitempty"`
	CreationTime       string  `json:"created,omitempty"`
	CPUUsed            float64 `json:"cpuUsed,omitempty"` // requested cores
	CPUCapacity        float64 `json:"cpuCap,omitempty"`
	CPUAllocatable     float64 `json:"cpuAlloc,omitempty"`
	CPUPercent         float64 `json:"cpuPct,omitempty"`
	MemUsed            float64 `json:"memUsed,omitempty"` // requested GiB
	MemCapacity        float64 `json:"memCap,omitempty"`
	MemAllocatable     float64 `json:"memAlloc,omitempty"`
	MemPercent         float64 `json:"memPct,omitempty"`
	PodCount           int     `json:"pods,omitempty"`
	GPUCapacity        float64 `json:"gpuCap,omitempty"`
	GPUAllocated       float64 `json:"gpuAlloc,omitempty"`
	GPUModel           string  `json:"gpuModel,omitempty"`
	GPUMemTotalMiB     float64 `json:"gpuMemTotal,omitempty"`
	GPUMemAllocatedMiB float64 `json:"gpuMemAlloc,omitempty"`
	GPUPods            int     `json:"gpuPods,omitempty"`
	HamiDetected       bool    `json:"hami,omitempty"`
	DisruptionReason   string  `json:"reason,omitempty"`
	LeavingSince       string  `json:"leaving,omitempty"` // marked for deletion (RFC3339)
}

// Snapshot is the cluster's placement at one moment.
//
// Gone holds the disruption reason of nodes that left since the previous
// sample, read at the moment they left. It is needed because a node can be
// disrupted and gone between two samples, so that no earlier sample saw the
// reason on the node itself. Callers may pass
// every reason they know; Add keeps only the nodes that actually just left.
type Snapshot struct {
	At    time.Time
	Nodes map[string]Node   // by name
	Pods  map[string]Pod    // by namespace/name
	Gone  map[string]string // reason by name, for nodes that left at this sample

	// Lifecycles are the steps read from Node events at this sample, by node
	// name (see lifecycle.go). Input only: Add keeps those of nodes that
	// left or are leaving and stores them beside the sample, not in it.
	Lifecycles map[string][]LifecycleStep
}

func (s *Snapshot) clone() *Snapshot {
	c := &Snapshot{At: s.At, Nodes: make(map[string]Node, len(s.Nodes)), Pods: make(map[string]Pod, len(s.Pods))}
	for k, v := range s.Nodes {
		c.Nodes[k] = v
	}
	for k, v := range s.Pods {
		c.Pods[k] = v
	}
	if len(s.Gone) > 0 {
		c.Gone = make(map[string]string, len(s.Gone))
		for k, v := range s.Gone {
			c.Gone[k] = v
		}
	}
	return c
}

type delta struct {
	nodesSet map[string]Node
	nodesDel []string
	podsSet  map[string]Pod
	podsDel  []string
	gone     map[string]string
}

type entry struct {
	at  time.Time
	key *Snapshot // a keyframe, or nil for a delta
	d   *delta
	// lc are node lifecycles saved with this entry: all tracked ones in a
	// keyframe (so a restore needs nothing older), the changed ones in a
	// delta.
	lc       map[string][]LifecycleStep
	departed map[string]time.Time // keyframes only
}

// Store is a concurrency-safe, delta-encoded ring of snapshots.
type Store struct {
	mu        sync.RWMutex
	retention time.Duration
	keyEvery  int
	entries   []entry
	last      *Snapshot
	sinceKey  int
	forceKey  bool
	// departed is when each node left the samples (or was last seen leaving),
	// and lifecycles how it went, by name (see lifecycle.go).
	departed   map[string]time.Time
	lifecycles map[string][]LifecycleStep
}

// New returns a store keeping retention of history, with a full keyframe
// every keyEvery samples (at least 1).
func New(retention time.Duration, keyEvery int) *Store {
	if keyEvery < 1 {
		keyEvery = 1
	}
	return &Store{retention: retention, keyEvery: keyEvery}
}

// Add records a snapshot and returns the entry it stored, encoded for a
// durable store (a keyframe or a delta). Snapshots must arrive in time
// order; one not after the last is ignored (ok false).
func (s *Store) Add(snap *Snapshot) (rec Record, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil && !snap.At.After(s.last.At) {
		return Record{}, false
	}
	c := snap.clone()
	c.Gone = goneReasons(s.last, c)
	s.trackDepartures(s.last, c)
	changed := s.mergeLifecycles(snap.Lifecycles)
	if s.last == nil || s.forceKey || s.sinceKey+1 >= s.keyEvery {
		s.forceKey = false
		s.entries = append(s.entries, entry{at: c.At, key: c, lc: copyLifecycles(s.lifecycles), departed: copyDeparted(s.departed)})
		s.sinceKey = 0
	} else {
		s.entries = append(s.entries, entry{at: c.At, d: diff(s.last, c), lc: changed})
		s.sinceKey++
	}
	s.last = c
	s.prune(c.At)
	s.pruneLifecycles(c.At.Add(-s.retention))
	return encodeEntry(s.entries[len(s.entries)-1]), true
}

// ForceKeyframe makes the next Add store a full keyframe. A durable store
// calls it after a failed write, so a lost delta never corrupts the states
// rebuilt after a restart.
func (s *Store) ForceKeyframe() {
	s.mu.Lock()
	s.forceKey = true
	s.mu.Unlock()
}

// prune drops whole segments (a keyframe and its deltas) that end before the
// retention cutoff, so the oldest entry is always a keyframe.
func (s *Store) prune(now time.Time) {
	cutoff := now.Add(-s.retention)
	drop := 0
	for i := 1; i < len(s.entries); i++ {
		if s.entries[i].key != nil && !s.entries[i].at.After(cutoff) {
			drop = i
		}
	}
	if drop > 0 {
		s.entries = append([]entry(nil), s.entries[drop:]...)
	}
}

// goneReasons keeps the reasons in next.Gone for nodes that were in prev
// and are not in next, and drops the rest (nil when none is left).
func goneReasons(prev, next *Snapshot) map[string]string {
	if prev == nil || len(next.Gone) == 0 {
		return nil
	}
	var out map[string]string
	for name, reason := range next.Gone {
		if _, was := prev.Nodes[name]; !was || reason == "" {
			continue
		}
		if _, still := next.Nodes[name]; still {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = reason
	}
	return out
}

func diff(prev, next *Snapshot) *delta {
	d := &delta{nodesSet: map[string]Node{}, podsSet: map[string]Pod{}, gone: next.Gone}
	for k, n := range next.Nodes {
		if old, ok := prev.Nodes[k]; !ok || old != n {
			d.nodesSet[k] = n
		}
	}
	for k := range prev.Nodes {
		if _, ok := next.Nodes[k]; !ok {
			d.nodesDel = append(d.nodesDel, k)
		}
	}
	for k, p := range next.Pods {
		if old, ok := prev.Pods[k]; !ok || !podEqual(old, p) {
			d.podsSet[k] = p
		}
	}
	for k := range prev.Pods {
		if _, ok := next.Pods[k]; !ok {
			d.podsDel = append(d.podsDel, k)
		}
	}
	return d
}

func podEqual(a, b Pod) bool {
	if a.Namespace != b.Namespace || a.Name != b.Name || a.Node != b.Node || a.WorkloadName != b.WorkloadName ||
		a.WorkloadType != b.WorkloadType || a.QOSClass != b.QOSClass || a.CPUCores != b.CPUCores || a.MemoryGiB != b.MemoryGiB ||
		a.GPU != b.GPU || a.GPUMemMiB != b.GPUMemMiB || len(a.GPUDevices) != len(b.GPUDevices) {
		return false
	}
	for i := range a.GPUDevices {
		if a.GPUDevices[i] != b.GPUDevices[i] {
			return false
		}
	}
	return true
}

func (d *delta) apply(s *Snapshot) {
	for k, n := range d.nodesSet {
		s.Nodes[k] = n
	}
	for _, k := range d.nodesDel {
		delete(s.Nodes, k)
	}
	for k, p := range d.podsSet {
		s.Pods[k] = p
	}
	for _, k := range d.podsDel {
		delete(s.Pods, k)
	}
	s.Gone = d.gone // per sample, never carried forward
}

// At rebuilds the latest snapshot taken at or before t. ok is false when the
// store is empty or t is before the first sample.
func (s *Store) At(t time.Time) (*Snapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx := sort.Search(len(s.entries), func(i int) bool { return s.entries[i].at.After(t) }) - 1
	if idx < 0 {
		return nil, false
	}
	k := idx
	for s.entries[k].key == nil {
		k--
	}
	snap := s.entries[k].key.clone()
	for i := k + 1; i <= idx; i++ {
		s.entries[i].d.apply(snap)
	}
	snap.At = s.entries[idx].at
	return snap, true
}

// Range returns the first and last sample times and the sample count.
func (s *Store) Range() (first, last time.Time, count int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.entries) == 0 {
		return time.Time{}, time.Time{}, 0
	}
	return s.entries[0].at, s.entries[len(s.entries)-1].at, len(s.entries)
}

// Event is a change between two consecutive samples.
type Event struct {
	At           time.Time `json:"at"`
	Type         string    `json:"type"` // node-added, node-removed, pod-moved
	Node         string    `json:"node,omitempty"`
	NodePool     string    `json:"nodePool,omitempty"`
	InstanceType string    `json:"instanceType,omitempty"`
	CapacityType string    `json:"capacityType,omitempty"`
	Reason       string    `json:"reason,omitempty"` // last Karpenter disruption reason seen (node-removed)
	Pods         int       `json:"pods,omitempty"`   // pods on the node before it was drained (node-removed)
	// Lifecycle is how the node went, oldest step first (node-removed, when
	// its events were seen); GoneAt is when its Node object was deleted.
	// At is the first sample without it.
	Lifecycle []LifecycleStep `json:"lifecycle,omitempty"`
	GoneAt    *time.Time      `json:"goneAt,omitempty"`
	Pod       string          `json:"pod,omitempty"` // pod-moved
	From      string          `json:"from,omitempty"`
	To        string          `json:"to,omitempty"`
}

// Events lists node launches and terminations and pod moves (same pod name
// on a different node, e.g. a StatefulSet replica rescheduled) after since,
// oldest first.
func (s *Store) Events(since time.Time) []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Event
	var state *Snapshot
	drained := map[string]int{} // pods on a node when its removal began
	for _, e := range s.entries {
		var next *Snapshot
		if e.key != nil {
			next = e.key.clone()
		} else {
			next = state.clone()
			e.d.apply(next)
		}
		next.At = e.at
		if state != nil {
			podsOn := state.podsPerNode()
			for name, n := range next.Nodes {
				if n.LeavingSince == "" {
					delete(drained, name)
				} else if _, seen := drained[name]; !seen {
					drained[name] = podsOn[name]
				}
			}
			if e.at.After(since) {
				out = append(out, changes(state, next, s.lifecycles, drained)...)
			}
		}
		state = next
	}
	return out
}

func (s *Snapshot) podsPerNode() map[string]int {
	podsOn := map[string]int{}
	for _, p := range s.Pods {
		podsOn[p.Node]++
	}
	return podsOn
}

// changes lists what happened between two samples. drained is how many pods a
// node had when its removal began, for the nodes seen on their way out.
func changes(prev, next *Snapshot, lifecycles map[string][]LifecycleStep, drained map[string]int) []Event {
	var out []Event
	podsOn := prev.podsPerNode()
	for _, name := range sortedKeys(next.Nodes) {
		if _, ok := prev.Nodes[name]; !ok {
			n := next.Nodes[name]
			out = append(out, Event{At: next.At, Type: "node-added", Node: name, NodePool: n.NodePool, InstanceType: n.InstanceType, CapacityType: n.CapacityType})
		}
	}
	for _, name := range sortedKeys(prev.Nodes) {
		if _, ok := next.Nodes[name]; !ok {
			n := prev.Nodes[name]
			reason := next.Gone[name] // read when it left, see Snapshot
			if reason == "" {
				reason = n.DisruptionReason
			}
			pods := max(podsOn[name], drained[name])
			ev := Event{At: next.At, Type: "node-removed", Node: name, NodePool: n.NodePool, InstanceType: n.InstanceType,
				CapacityType: n.CapacityType, Reason: reason, Pods: pods}
			if steps := lifecycles[name]; len(steps) > 0 {
				ev.Lifecycle = append([]LifecycleStep(nil), steps...)
				for _, st := range steps {
					switch {
					case st.Kind == "removed":
						goneAt := st.At
						ev.GoneAt = &goneAt
					case st.Kind == "disrupted" && ev.Reason == "" && st.Message != "":
						ev.Reason = st.Message
					}
				}
			}
			out = append(out, ev)
		}
	}
	for _, key := range sortedKeys(next.Pods) {
		p := next.Pods[key]
		if old, ok := prev.Pods[key]; ok && old.Node != p.Node && old.Node != "" && p.Node != "" {
			out = append(out, Event{At: next.At, Type: "pod-moved", Pod: key, From: old.Node, To: p.Node})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
