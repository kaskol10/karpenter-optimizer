package footprint

import (
	"sort"
	"sync"
	"time"
)

// DefaultRetention keeps thirteen months, so a month stays comparable with
// the same month a year before.
const DefaultRetention = 400 * 24 * time.Hour

// MemStore is a Store that lives in memory and is lost on restart. The
// collector refills it from the provider.
type MemStore struct {
	mu        sync.RWMutex
	days      map[string][]Row
	shares    map[string]map[ShareKey]float64
	retention time.Duration
	now       func() time.Time
}

// NewMemStore returns an empty in-memory store.
func NewMemStore(retention time.Duration) *MemStore {
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &MemStore{days: map[string][]Row{}, shares: map[string]map[ShareKey]float64{}, retention: retention, now: time.Now}
}

func (m *MemStore) ReplaceDay(day string, rows []Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.days[day] = append([]Row(nil), rows...)
	cutoff := m.now().UTC().Add(-m.retention).Format(DayLayout)
	for d := range m.days {
		if d < cutoff {
			delete(m.days, d)
		}
	}
	return nil
}

func (m *MemStore) Rows(from, to string) ([]Row, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var days []string
	for d := range m.days {
		if d >= from && d <= to {
			days = append(days, d)
		}
	}
	sort.Strings(days)
	var out []Row
	for _, d := range days {
		out = append(out, m.days[d]...)
	}
	return out, nil
}

func (m *MemStore) Bounds() (string, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var first, last string
	for d := range m.days {
		if first == "" || d < first {
			first = d
		}
		if d > last {
			last = d
		}
	}
	return first, last, nil
}

func (m *MemStore) AddShares(rows []ShareRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rows {
		if m.shares[r.Day] == nil {
			m.shares[r.Day] = map[ShareKey]float64{}
		}
		m.shares[r.Day][r.ShareKey] += r.Seconds
	}
	cutoff := m.now().UTC().Add(-m.retention).Format(DayLayout)
	for d := range m.shares {
		if d < cutoff {
			delete(m.shares, d)
		}
	}
	return nil
}

func (m *MemStore) Shares(from, to string) ([]ShareRow, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ShareRow
	first := ""
	for d, keys := range m.shares {
		if first == "" || d < first {
			first = d
		}
		if d < from || d > to {
			continue
		}
		for k, sec := range keys {
			out = append(out, ShareRow{Day: d, ShareKey: k, Seconds: sec})
		}
	}
	return out, first, nil
}

func (m *MemStore) Close() error { return nil }
