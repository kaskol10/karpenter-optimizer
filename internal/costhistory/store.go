// Package costhistory keeps what each workload, the free room of each NodePool
// and the volumes nobody uses cost per day, to say later why the cost changed.
package costhistory

import (
	"maps"
	"slices"
	"sort"
	"sync"
	"time"
)

// DayLayout is how days are written: UTC dates.
const DayLayout = "2006-01-02"

// Kinds of rows. Workload, Free, Volumes, Balancers, Internet and Unsplit add up to the whole.
const (
	Workload = "workload"
	Free     = "free"    // room of a NodePool that no pod holds; Units are its nodes
	Volumes  = "volumes" // of a namespace, that no pod mounts; Units are volumes
	// Balancers is a load balancer of the cloud, by the Service or Ingress that
	// asked for it; Units are load balancers. Older days have none.
	Balancers = "balancers"
	// Internet is what an HTTPRoute or Ingress answered to the internet; Units are GB a day
	// times the hours. Older days have none.
	Internet = "internet"
	Unsplit  = "unsplit" // nodes of unknown size
	// Hours is how much of the day was sampled: Units are hours, without cost.
	Hours = "hours"
	// GPU is what the GPU nodes cost, to know a price while there are none.
	// It is in the rows above already, so Cost is 0 and Units has it: money in
	// the row GPUMoney, and the hours of the GPUs in GPUHours.
	GPU      = "gpu"
	GPUMoney = "money"
	GPUHours = "hours"
	// Storage is what the volumes that a workload mounts cost, to tell them from
	// its nodes. It is in the row of the workload already, so Cost is 0 and Units
	// has the money. A day that has it has a row without a name too, also when
	// nothing mounts a volume. Older days have none.
	Storage = "storage"
	// Price and Priced give the price of an hour of a node type or load balancer
	// type: Units are the money and the hours of all of them. Namespace is the
	// capacity type of a node, or balancer. The money is in the rows above
	// already, so Cost is 0. Older days have none.
	Price  = "price"
	Priced = "priced"
	// Room is the free room of a NodePool or node group, and Held what a workload
	// held there: Units are the money. The name of Held is "workload/pool". The
	// money is in Free and Workload already, so Cost is 0. A day that has them has
	// a Room without a name too. DaemonSets have no Held. Older days have none.
	Room = "room"
	Held = "held"
	// Used is the part of the cost of a workload that it really used, and
	// Unmeasured the part that nothing says it of: Units are the money. It is in
	// Workload already, so Cost is 0. A day that has them has a Used without a
	// name too, with the hours they stand for. Older days have none.
	Used       = "used"
	Unmeasured = "unmeasured"
	// Filled says that the day was worked out later, from what Prometheus kept
	// and today's prices, and not recorded: Units are its hours.
	Filled = "filled"
)

// Row is a cost of one day. Cost is money, Units is pods, nodes or volumes
// times the hours they were there.
type Row struct {
	Day       string
	Kind      string
	Namespace string
	Name      string
	Cost      float64
	Units     float64
}

// Store keeps rows by day.
type Store interface {
	// Add adds rows to what their days already have. at is until when they count.
	Add(at time.Time, rows []Row) error
	// Fill adds the rows of a day that has none yet, all or nothing, and says
	// whether it did. Last stays as it is.
	Fill(day string, rows []Row) (bool, error)
	// Last is the newest at of Add; zero when there is none.
	Last() (time.Time, error)
	// First is the oldest day with a row; empty when there is none.
	First() (string, error)
	// Rows returns the days from and to, both included, by day.
	Rows(from, to string) ([]Row, error)
	Close() error
}

type rowKey struct{ day, kind, namespace, name string }

// MemStore keeps rows in memory; a restart loses them.
type MemStore struct {
	mu        sync.Mutex
	rows      map[rowKey]Row
	last      time.Time
	retention Retention
	now       func() time.Time
}

// NewMemStore returns an empty in-memory store.
func NewMemStore(retention Retention) *MemStore {
	return &MemStore{rows: map[rowKey]Row{}, retention: retention, now: time.Now}
}

// Add implements Store.
func (m *MemStore) Add(at time.Time, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if at.After(m.last) {
		m.last = at
	}
	for _, r := range rows {
		k := rowKey{r.Day, r.Kind, r.Namespace, r.Name}
		have := m.rows[k]
		r.Cost += have.Cost
		r.Units += have.Units
		m.rows[k] = r
	}
	m.purge()
	return nil
}

// Fill implements Store.
func (m *MemStore) Fill(day string, rows []Row) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.rows {
		if k.day == day {
			return false, nil
		}
	}
	for _, r := range rows {
		m.rows[rowKey{day, r.Kind, r.Namespace, r.Name}] = r
	}
	m.purge()
	return true, nil
}

// purge drops the days that the retention does not keep.
func (m *MemStore) purge() {
	first, today := m.retention.firstDay(m.now()), m.now().UTC().Format(DayLayout)
	sizes := map[string]int64{}
	for k, r := range m.rows {
		sizes[k.day] += r.bytes()
	}
	if m.retention.Bytes > 0 {
		var total int64
		days := slices.Sorted(maps.Keys(sizes))
		for _, d := range slices.Backward(days) {
			if total += sizes[d]; total > m.retention.Bytes && d < today {
				first = max(first, nextDay(d))
				break
			}
		}
	}
	for k := range m.rows {
		if k.day < first {
			delete(m.rows, k)
		}
	}
}

func nextDay(d string) string {
	t, _ := time.Parse(DayLayout, d)
	return t.AddDate(0, 0, 1).Format(DayLayout)
}

// Last implements Store.
func (m *MemStore) Last() (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last, nil
}

// First implements Store.
func (m *MemStore) First() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	first := ""
	for k := range m.rows {
		if first == "" || k.day < first {
			first = k.day
		}
	}
	return first, nil
}

// Rows implements Store.
func (m *MemStore) Rows(from, to string) ([]Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Row
	for _, r := range m.rows {
		if r.Day >= from && r.Day <= to {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return out, nil
}

// Close implements Store.
func (m *MemStore) Close() error { return nil }
