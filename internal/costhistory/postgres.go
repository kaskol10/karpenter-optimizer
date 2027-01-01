package costhistory

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is a durable Store.
type PostgresStore struct {
	pool      *pgxpool.Pool
	retention Retention
	now       func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS cost_daily (
    day       DATE NOT NULL,
    kind      TEXT NOT NULL,
    namespace TEXT NOT NULL DEFAULT '',
    name      TEXT NOT NULL DEFAULT '',
    cost      DOUBLE PRECISION NOT NULL DEFAULT 0,
    units     DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, kind, namespace, name)
);
ALTER TABLE cost_daily ADD COLUMN IF NOT EXISTS counted_until TIMESTAMPTZ;
`

// NewPostgres connects to the DSN and ensures the schema exists. It returns
// an error when the database is unreachable so the caller can fall back to
// the in-memory store.
func NewPostgres(ctx context.Context, dsn string, retention Retention) (*PostgresStore, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("cost history: new pool: %w", err)
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cost history: schema: %w", err)
	}
	return &PostgresStore{pool: pool, retention: retention, now: time.Now}, nil
}

// Add implements Store, all rows or none.
func (p *PostgresStore) Add(at time.Time, rows []Row) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	batch := &pgx.Batch{}
	for _, r := range rows {
		batch.Queue(`
            INSERT INTO cost_daily (day, kind, namespace, name, cost, units, counted_until)
            VALUES ($1, $2, $3, $4, $5, $6, $7)
            ON CONFLICT (day, kind, namespace, name) DO UPDATE SET
                cost = cost_daily.cost + excluded.cost,
                units = cost_daily.units + excluded.units,
                counted_until = GREATEST(cost_daily.counted_until, excluded.counted_until)`,
			r.Day, r.Kind, r.Namespace, r.Name, r.Cost, r.Units, at)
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
	if err := p.purge(ctx); err != nil { // the rows are in, and the next Add tries again
		log.Printf("cost history: could not delete old days: %v", err)
	}
	return nil
}

// Fill implements Store. The lock is for two replicas that fill the same day.
func (p *PostgresStore) Fill(day string, rows []Row) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('cost_daily'))`); err != nil {
		return false, err
	}
	var there bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cost_daily WHERE day = $1)`, day).Scan(&there); err != nil || there {
		return false, err
	}
	batch := &pgx.Batch{}
	for _, r := range rows {
		batch.Queue(`INSERT INTO cost_daily (day, kind, namespace, name, cost, units) VALUES ($1, $2, $3, $4, $5, $6)`,
			day, r.Kind, r.Namespace, r.Name, r.Cost, r.Units)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// purge drops the days that the retention does not keep. The day leads the
// primary key; the size is the sum of Row.bytes.
func (p *PostgresStore) purge(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM cost_daily WHERE day < $1`, p.retention.firstDay(p.now())); err != nil || p.retention.Bytes <= 0 {
		return err
	}
	_, err := p.pool.Exec(ctx, `
        WITH sizes AS (
            SELECT day, sum($1::bigint + 2 * (octet_length(kind) + octet_length(namespace) + octet_length(name))) AS bytes
            FROM cost_daily GROUP BY day
        ), totals AS (
            SELECT day, sum(bytes) OVER (ORDER BY day DESC) AS bytes FROM sizes
        )
        DELETE FROM cost_daily WHERE day <= (SELECT max(day) FROM totals WHERE bytes > $2::bigint AND day < $3)`,
		int64(rowBytes), p.retention.Bytes, p.now().UTC().Format(DayLayout))
	return err
}

// Last implements Store.
func (p *PostgresStore) Last() (time.Time, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var at *time.Time
	if err := p.pool.QueryRow(ctx, `SELECT max(counted_until) FROM cost_daily`).Scan(&at); err != nil || at == nil {
		return time.Time{}, err
	}
	return *at, nil
}

// First implements Store.
func (p *PostgresStore) First() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var day *string
	if err := p.pool.QueryRow(ctx, `SELECT to_char(min(day), 'YYYY-MM-DD') FROM cost_daily`).Scan(&day); err != nil || day == nil {
		return "", err
	}
	return *day, nil
}

// Rows implements Store.
func (p *PostgresStore) Rows(from, to string) ([]Row, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := p.pool.Query(ctx, `
        SELECT day, kind, namespace, name, cost, units
        FROM cost_daily WHERE day BETWEEN $1 AND $2
        ORDER BY day, kind, namespace, name`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var day time.Time
		var r Row
		if err := rows.Scan(&day, &r.Kind, &r.Namespace, &r.Name, &r.Cost, &r.Units); err != nil {
			return nil, err
		}
		r.Day = day.UTC().Format(DayLayout)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Close implements Store.
func (p *PostgresStore) Close() error {
	p.pool.Close()
	return nil
}
