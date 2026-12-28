package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DayLayout is how days are written: UTC dates.
const DayLayout = "2006-01-02"

// PostgresDays keeps the days that are over, so that a restart does not read
// them again and they outlive the retention of Prometheus. A row per day: they
// are only ever read whole.
type PostgresDays struct{ pool *pgxpool.Pool }

const daysSchema = `
CREATE TABLE IF NOT EXISTS container_usage_daily (
    day        DATE PRIMARY KEY,
    coverage   DOUBLE PRECISION NOT NULL,
    containers JSONB NOT NULL
);
`

// NewPostgresDays connects to the DSN and ensures the schema exists.
func NewPostgresDays(ctx context.Context, dsn string) (*PostgresDays, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("days of use: new pool: %w", err)
	}
	if _, err := pool.Exec(ctx, daysSchema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("days of use: schema: %w", err)
	}
	return &PostgresDays{pool: pool}, nil
}

// Load returns the days from the given one on, by date.
func (p *PostgresDays) Load(ctx context.Context, from string) (map[string]*ContainerDay, error) {
	rows, err := p.pool.Query(ctx, `SELECT day, coverage, containers FROM container_usage_daily WHERE day >= $1`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*ContainerDay{}
	for rows.Next() {
		var date time.Time
		var containers []byte
		day := &ContainerDay{}
		if err := rows.Scan(&date, &day.Coverage, &containers); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(containers, &day.Containers); err != nil {
			return nil, err
		}
		out[date.Format(DayLayout)] = day
	}
	return out, rows.Err()
}

// Save keeps a day and drops those before keepFrom.
func (p *PostgresDays) Save(ctx context.Context, date string, day *ContainerDay, keepFrom string) error {
	containers, err := json.Marshal(day.Containers)
	if err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx, `
        INSERT INTO container_usage_daily (day, coverage, containers) VALUES ($1, $2, $3)
        ON CONFLICT (day) DO UPDATE SET coverage = excluded.coverage, containers = excluded.containers`,
		date, day.Coverage, string(containers)); err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `DELETE FROM container_usage_daily WHERE day < $1`, keepFrom)
	return err
}

// Close closes the connections.
func (p *PostgresDays) Close() { p.pool.Close() }
