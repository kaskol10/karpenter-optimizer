package gatewayusage

import (
	"sort"
	"sync"
	"time"
)

// MemStore is an in-memory Store. It resets on process restart and is used
// when no Postgres DSN is configured.
type MemStore struct {
	mu        sync.RWMutex
	days      map[string]map[Key]*Row
	retention time.Duration
	now       func() time.Time
}

// NewMemStore creates a Store that keeps days for retention.
func NewMemStore(retention time.Duration) *MemStore {
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &MemStore{days: map[string]map[Key]*Row{}, retention: retention, now: time.Now}
}

// SetNow overrides the clock (tests).
func (m *MemStore) SetNow(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = fn
}

func (m *MemStore) Add(deltas []Delta) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range deltas {
		day := DayOf(d.TS)
		keys := m.days[day]
		if keys == nil {
			keys = map[Key]*Row{}
			m.days[day] = keys
		}
		r := keys[d.Key]
		if r == nil {
			r = &Row{Day: day, Key: d.Key}
			keys[d.Key] = r
		}
		r.Counters.add(d.Counters)
		if len(d.TTFT) > 0 {
			if r.TTFT == nil {
				r.TTFT = Buckets{}
			}
			r.TTFT.add(d.TTFT)
		}
	}
	cutoff := DayOf(m.now().Add(-m.retention))
	for day := range m.days {
		if day < cutoff {
			delete(m.days, day)
		}
	}
	return nil
}

func (m *MemStore) Rows(q Query) ([]Row, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Row
	for day, keys := range m.days {
		for k, r := range keys {
			if !q.matches(day, k) {
				continue
			}
			row := *r
			if r.TTFT != nil {
				row.TTFT = Buckets{}
				row.TTFT.add(r.TTFT)
			}
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		return less(out[i].Key, out[j].Key)
	})
	return out, nil
}

func (m *MemStore) FirstDay() (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	first := ""
	for day := range m.days {
		if first == "" || day < first {
			first = day
		}
	}
	return first, nil
}

func (m *MemStore) Close() error { return nil }
