package infrastructure

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

const suppressionSchema = `
CREATE TABLE IF NOT EXISTS campaign_suppressions (
    tenant_id TEXT NOT NULL,
    destination TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, destination)
);
`

type PostgresSuppressionRepository struct {
	db *sql.DB
}

func NewPostgresSuppressionRepository(db *sql.DB) *PostgresSuppressionRepository {
	return &PostgresSuppressionRepository{db: db}
}

func (r *PostgresSuppressionRepository) EnsureSchema(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, suppressionSchema)
	return err
}

func (r *PostgresSuppressionRepository) IsSuppressed(ctx context.Context, tenantID, destination string) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM campaign_suppressions WHERE tenant_id = $1 AND destination = $2)`,
		tenantID, strings.TrimSpace(destination),
	).Scan(&exists)
	return exists, err
}

func (r *PostgresSuppressionRepository) Suppress(ctx context.Context, tenantID, destination, reason string) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO campaign_suppressions (tenant_id, destination, reason, created_at)
         VALUES ($1,$2,$3,$4)
         ON CONFLICT (tenant_id, destination) DO UPDATE SET reason = EXCLUDED.reason`,
		tenantID, strings.TrimSpace(destination), reason, time.Now().UTC(),
	)
	return err
}

func (r *PostgresSuppressionRepository) Release(ctx context.Context, tenantID, destination string) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM campaign_suppressions WHERE tenant_id = $1 AND destination = $2`,
		tenantID, strings.TrimSpace(destination),
	)
	return err
}
