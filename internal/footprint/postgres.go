package footprint

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is a durable Store, so the history outlives restarts and
// whatever period the provider keeps.
type PostgresStore struct {
	pool      *pgxpool.Pool
	retention time.Duration
	now       func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS footprint_daily (
    day      DATE NOT NULL,
    project  TEXT NOT NULL DEFAULT '',
    locality TEXT NOT NULL DEFAULT '',
    sku      TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    kg_co2e  DOUBLE PRECISION NOT NULL DEFAULT 0,
    m3_water DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, project, locality, sku)
);
CREATE TABLE IF NOT EXISTS footprint_gpu_share_daily (
    day           DATE NOT NULL,
    instance_type TEXT NOT NULL DEFAULT '',
    zone          TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL DEFAULT '',
    seconds       DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, instance_type, zone, model)
);
`

// NewPostgres connects to the DSN and ensures the schema exists. It returns
// an error when the database is unreachable so the caller can fall back to
// the in-memory store.
func NewPostgres(ctx context.Context, dsn string, retention time.Duration) (*PostgresStore, error) {
	if retention <= 0 {
		retention = DefaultRetention
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("footprint: new pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("footprint: ping: %w", err)
	}
	schemaCtx, sCancel := context.WithTimeout(ctx, 10*time.Second)
	defer sCancel()
	if _, err := pool.Exec(schemaCtx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("footprint: schema: %w", err)
	}
	return &PostgresStore{pool: pool, retention: retention, now: time.Now}, nil
}

func (p *PostgresStore) ReplaceDay(day string, rows []Row) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	batch := &pgx.Batch{}
	batch.Queue(`DELETE FROM footprint_daily WHERE day = $1`, day)
	for _, r := range rows {
		// Two rows with one key would be the provider repeating itself:
		// they are added up instead of failing the day.
		batch.Queue(`
            INSERT INTO footprint_daily (day, project, locality, sku, category, kg_co2e, m3_water)
            VALUES ($1, $2, $3, $4, $5, $6, $7)
            ON CONFLICT (day, project, locality, sku) DO UPDATE SET
                kg_co2e = footprint_daily.kg_co2e + excluded.kg_co2e,
                m3_water = footprint_daily.m3_water + excluded.m3_water`,
			day, r.Project, r.Locality, r.SKU, r.Category, r.KgCO2e, r.M3Water)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Best-effort retention purge (the day leads the primary key).
	cutoff := p.now().UTC().Add(-p.retention).Format(DayLayout)
	_, _ = p.pool.Exec(ctx, `DELETE FROM footprint_daily WHERE day < $1`, cutoff)
	return nil
}

func (p *PostgresStore) Rows(from, to string) ([]Row, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := p.pool.Query(ctx, `
        SELECT day, project, locality, sku, category, kg_co2e, m3_water
        FROM footprint_daily WHERE day BETWEEN $1 AND $2
        ORDER BY day, project, locality, sku`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var day time.Time
		var r Row
		if err := rows.Scan(&day, &r.Project, &r.Locality, &r.SKU, &r.Category, &r.KgCO2e, &r.M3Water); err != nil {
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
	if err := p.pool.QueryRow(ctx, `SELECT min(day), max(day) FROM footprint_daily`).Scan(&first, &last); err != nil {
		return "", "", err
	}
	if first == nil || last == nil {
		return "", "", nil
	}
	return first.UTC().Format(DayLayout), last.UTC().Format(DayLayout), nil
}

func (p *PostgresStore) AddShares(rows []ShareRow) error {
	if len(rows) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	batch := &pgx.Batch{}
	for _, r := range rows {
		batch.Queue(`
            INSERT INTO footprint_gpu_share_daily (day, instance_type, zone, model, seconds)
            VALUES ($1, $2, $3, $4, $5)
            ON CONFLICT (day, instance_type, zone, model) DO UPDATE SET
                seconds = footprint_gpu_share_daily.seconds + excluded.seconds`,
			r.Day, r.InstanceType, r.Zone, r.Model, r.Seconds)
	}
	if err := p.pool.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	cutoff := p.now().UTC().Add(-p.retention).Format(DayLayout)
	_, _ = p.pool.Exec(ctx, `DELETE FROM footprint_gpu_share_daily WHERE day < $1`, cutoff)
	return nil
}

func (p *PostgresStore) Shares(from, to string) ([]ShareRow, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var first *time.Time
	if err := p.pool.QueryRow(ctx, `SELECT min(day) FROM footprint_gpu_share_daily`).Scan(&first); err != nil {
		return nil, "", err
	}
	if first == nil {
		return nil, "", nil
	}
	rows, err := p.pool.Query(ctx, `
        SELECT day, instance_type, zone, model, seconds
        FROM footprint_gpu_share_daily WHERE day BETWEEN $1 AND $2
        ORDER BY day, instance_type, zone, model`, from, to)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []ShareRow
	for rows.Next() {
		var day time.Time
		var r ShareRow
		if err := rows.Scan(&day, &r.InstanceType, &r.Zone, &r.Model, &r.Seconds); err != nil {
			return nil, "", err
		}
		r.Day = day.UTC().Format(DayLayout)
		out = append(out, r)
	}
	return out, first.UTC().Format(DayLayout), rows.Err()
}

func (p *PostgresStore) Close() error {
	if p.pool != nil {
		p.pool.Close()
	}
	return nil
}
