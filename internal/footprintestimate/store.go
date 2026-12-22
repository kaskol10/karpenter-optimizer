package footprintestimate

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultRetention keeps thirteen months, like the reported footprint.
const DefaultRetention = 400 * 24 * time.Hour

// MemStore is a Store in memory. After a restart only the days Prometheus
// still holds come back.
type MemStore struct {
	mu        sync.RWMutex
	days      map[string][]Row
	retention time.Duration
	now       func() time.Time
}

// NewMemStore returns an empty in-memory store.
func NewMemStore(retention time.Duration) *MemStore {
	if retention <= 0 {
		retention = DefaultRetention
	}
	return &MemStore{days: map[string][]Row{}, retention: retention, now: time.Now}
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
	var out []Row
	for d, rows := range m.days {
		if d >= from && d <= to {
			out = append(out, rows...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out, nil
}

func (m *MemStore) Bounds() (first, last string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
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

func (m *MemStore) Close() error { return nil }

// PostgresStore is a durable Store: the history outlives Prometheus'
// retention.
type PostgresStore struct {
	pool      *pgxpool.Pool
	retention time.Duration
	now       func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS footprint_estimate_daily (
    day                DATE NOT NULL,
    instance_type      TEXT NOT NULL DEFAULT '',
    region             TEXT NOT NULL DEFAULT '',
    node_hours         DOUBLE PRECISION NOT NULL DEFAULT 0,
    reason             TEXT NOT NULL DEFAULT '',
    kg_manufacturing   DOUBLE PRECISION NOT NULL DEFAULT 0,
    kg_electricity     DOUBLE PRECISION NOT NULL DEFAULT 0,
    kwh                DOUBLE PRECISION NOT NULL DEFAULT 0,
    pue                DOUBLE PRECISION NOT NULL DEFAULT 0,
    grid_kg_per_kwh    DOUBLE PRECISION NOT NULL DEFAULT 0,
    measured_gpu_hours DOUBLE PRECISION NOT NULL DEFAULT 0,
    assumed_load_hours DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, instance_type, region)
);
`

const columns = `day, instance_type, region, node_hours, reason, kg_manufacturing, kg_electricity, kwh, pue, grid_kg_per_kwh, measured_gpu_hours, assumed_load_hours`

// NewPostgres connects to the DSN and ensures the schema exists.
func NewPostgres(ctx context.Context, dsn string, retention time.Duration) (*PostgresStore, error) {
	if retention <= 0 {
		retention = DefaultRetention
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("footprint estimate: new pool: %w", err)
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("footprint estimate: schema: %w", err)
	}
	return &PostgresStore{pool: pool, retention: retention, now: time.Now}, nil
}

func (p *PostgresStore) ReplaceDay(day string, rows []Row) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	batch := &pgx.Batch{}
	batch.Queue(`DELETE FROM footprint_estimate_daily WHERE day = $1 OR day < $2`,
		day, p.now().UTC().Add(-p.retention).Format(DayLayout))
	for _, r := range rows {
		batch.Queue(`INSERT INTO footprint_estimate_daily (`+columns+`)
            VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			day, r.InstanceType, r.Region, r.NodeHours, r.Reason, r.KgManufacturing, r.KgElectricity,
			r.KWh, r.PUE, r.GridKgPerKWh, r.MeasuredGPUHours, r.AssumedLoadHours)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) Rows(from, to string) ([]Row, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT `+columns+` FROM footprint_estimate_daily
        WHERE day BETWEEN $1 AND $2 ORDER BY day, instance_type, region`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var day time.Time
		var r Row
		if err := rows.Scan(&day, &r.InstanceType, &r.Region, &r.NodeHours, &r.Reason, &r.KgManufacturing, &r.KgElectricity,
			&r.KWh, &r.PUE, &r.GridKgPerKWh, &r.MeasuredGPUHours, &r.AssumedLoadHours); err != nil {
			return nil, err
		}
		r.Day = day.UTC().Format(DayLayout)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PostgresStore) Bounds() (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var first, last *time.Time
	if err := p.pool.QueryRow(ctx, `SELECT min(day), max(day) FROM footprint_estimate_daily`).Scan(&first, &last); err != nil {
		return "", "", err
	}
	if first == nil || last == nil {
		return "", "", nil
	}
	return first.UTC().Format(DayLayout), last.UTC().Format(DayLayout), nil
}

func (p *PostgresStore) Close() error {
	p.pool.Close()
	return nil
}
