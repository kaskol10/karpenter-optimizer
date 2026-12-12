package gatewayusage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultRetention keeps thirteen months, so twelve closed months stay
// available next to the month in progress.
const DefaultRetention = 400 * 24 * time.Hour

// PostgresStore is a durable Store backed by Postgres (e.g. CNPG), so usage
// history survives restarts and outlives Prometheus' retention.
type PostgresStore struct {
	pool      *pgxpool.Pool
	retention time.Duration
	now       func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS gateway_usage_daily (
    day     DATE NOT NULL,
    team    TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    model   TEXT NOT NULL DEFAULT '',
    input   DOUBLE PRECISION NOT NULL DEFAULT 0,
    cached  DOUBLE PRECISION NOT NULL DEFAULT 0,
    output  DOUBLE PRECISION NOT NULL DEFAULT 0,
    requests DOUBLE PRECISION NOT NULL DEFAULT 0,
    failed  DOUBLE PRECISION NOT NULL DEFAULT 0,
    spend   DOUBLE PRECISION NOT NULL DEFAULT 0,
    spend_no_cache DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, team, api_key, model)
);
CREATE TABLE IF NOT EXISTS gateway_usage_ttft (
    day     DATE NOT NULL,
    team    TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    model   TEXT NOT NULL DEFAULT '',
    le      DOUBLE PRECISION NOT NULL,
    count   DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, team, api_key, model, le)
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
		return nil, fmt.Errorf("gatewayusage: new pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("gatewayusage: ping: %w", err)
	}
	schemaCtx, sCancel := context.WithTimeout(ctx, 10*time.Second)
	defer sCancel()
	if _, err := pool.Exec(schemaCtx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("gatewayusage: schema: %w", err)
	}
	return &PostgresStore{pool: pool, retention: retention, now: time.Now}, nil
}

func (p *PostgresStore) Add(deltas []Delta) error {
	if len(deltas) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, d := range deltas {
		day := DayOf(d.TS)
		if !d.Counters.isZero() {
			batch.Queue(`
                INSERT INTO gateway_usage_daily
                    (day, team, api_key, model, input, cached, output, requests, failed, spend, spend_no_cache)
                VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
                ON CONFLICT (day, team, api_key, model) DO UPDATE SET
                    input = gateway_usage_daily.input + excluded.input,
                    cached = gateway_usage_daily.cached + excluded.cached,
                    output = gateway_usage_daily.output + excluded.output,
                    requests = gateway_usage_daily.requests + excluded.requests,
                    failed = gateway_usage_daily.failed + excluded.failed,
                    spend = gateway_usage_daily.spend + excluded.spend,
                    spend_no_cache = gateway_usage_daily.spend_no_cache + excluded.spend_no_cache`,
				day, d.Team, d.APIKey, d.Model, d.Input, d.Cached, d.Output, d.Requests, d.Failed, d.Spend, d.SpendNoCache)
		}
		for le, n := range d.TTFT {
			batch.Queue(`
                INSERT INTO gateway_usage_ttft (day, team, api_key, model, le, count)
                VALUES ($1, $2, $3, $4, $5, $6)
                ON CONFLICT (day, team, api_key, model, le) DO UPDATE SET
                    count = gateway_usage_ttft.count + excluded.count`,
				day, d.Team, d.APIKey, d.Model, le, n)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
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
	// Best-effort retention purge (the day leads both primary keys).
	cutoff := DayOf(p.now().Add(-p.retention))
	_, _ = p.pool.Exec(ctx, `DELETE FROM gateway_usage_daily WHERE day < $1`, cutoff)
	_, _ = p.pool.Exec(ctx, `DELETE FROM gateway_usage_ttft WHERE day < $1`, cutoff)
	return nil
}

// where renders q as a WHERE clause and its arguments.
func where(q Query) (string, []any) {
	args := []any{q.From, q.To}
	conds := []string{"day BETWEEN $1 AND $2"}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if q.Team != "" {
		conds = append(conds, "team = "+arg(q.Team))
	}
	if q.Model != "" {
		conds = append(conds, "model = "+arg(q.Model))
	}
	var keyConds []string
	if len(q.Keys) > 0 {
		keyConds = append(keyConds, "api_key = ANY("+arg(q.Keys)+")")
	}
	if q.KeyPrefix != "" {
		keyConds = append(keyConds, "starts_with(api_key, "+arg(q.KeyPrefix)+")")
	}
	if len(keyConds) > 0 {
		conds = append(conds, "("+strings.Join(keyConds, " OR ")+")")
	}
	return "WHERE " + strings.Join(conds, " AND "), args
}

func (p *PostgresStore) Rows(q Query) ([]Row, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	clause, args := where(q)

	type rowKey struct {
		day string
		Key
	}
	index := map[rowKey]int{}
	var out []Row
	at := func(day time.Time, k Key) *Row {
		rk := rowKey{day.UTC().Format("2006-01-02"), k}
		i, ok := index[rk]
		if !ok {
			i = len(out)
			index[rk] = i
			out = append(out, Row{Day: rk.day, Key: k})
		}
		return &out[i]
	}

	rows, err := p.pool.Query(ctx, `
        SELECT day, team, api_key, model, input, cached, output, requests, failed, spend, spend_no_cache
        FROM gateway_usage_daily `+clause+`
        ORDER BY day, team, api_key, model`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var day time.Time
		var k Key
		var c Counters
		if err := rows.Scan(&day, &k.Team, &k.APIKey, &k.Model, &c.Input, &c.Cached, &c.Output, &c.Requests, &c.Failed, &c.Spend, &c.SpendNoCache); err != nil {
			rows.Close()
			return nil, err
		}
		at(day, k).Counters = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	buckets, err := p.pool.Query(ctx, `
        SELECT day, team, api_key, model, le, count
        FROM gateway_usage_ttft `+clause+`
        ORDER BY day, team, api_key, model`, args...)
	if err != nil {
		return nil, err
	}
	defer buckets.Close()
	for buckets.Next() {
		var day time.Time
		var k Key
		var le, n float64
		if err := buckets.Scan(&day, &k.Team, &k.APIKey, &k.Model, &le, &n); err != nil {
			return nil, err
		}
		r := at(day, k)
		if r.TTFT == nil {
			r.TTFT = Buckets{}
		}
		r.TTFT[le] = n
	}
	return out, buckets.Err()
}

func (p *PostgresStore) FirstDay() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var day *time.Time
	if err := p.pool.QueryRow(ctx, `SELECT min(day) FROM gateway_usage_daily`).Scan(&day); err != nil {
		return "", err
	}
	if day == nil {
		return "", nil
	}
	return day.UTC().Format("2006-01-02"), nil
}

func (p *PostgresStore) Close() error {
	if p.pool != nil {
		p.pool.Close()
	}
	return nil
}
