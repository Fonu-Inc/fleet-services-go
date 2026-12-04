-- Baseline schema for the dispatch service.
--
-- This is the schema the EnsureSchema methods create, written out in full so a
-- fresh database gets it in one pass, and with every later ADD COLUMN and index
-- restated so a database created by an older binary is upgraded to the same
-- shape. Every statement is idempotent: on a database that already has these
-- objects this file changes nothing.
--
-- Keep in step with the repositories in internal/dispatch/infrastructure. The
-- equivalence test in pkg/db/migrate compares this file's result against the
-- result of running EnsureSchema.

-- +goose Up

CREATE TABLE IF NOT EXISTS dispatch_jobs (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    reference TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    priority TEXT NOT NULL,
    pickup_address TEXT NOT NULL,
    dropoff_address TEXT NOT NULL,
    cargo_type TEXT NOT NULL DEFAULT '',
    cargo_description TEXT NOT NULL DEFAULT '',
    assigned_driver_id TEXT NOT NULL DEFAULT '',
    assigned_driver_phone TEXT NOT NULL DEFAULT '',
    assigned_vehicle_id TEXT NOT NULL DEFAULT '',
    created_by TEXT NULL,
    deadline TIMESTAMPTZ NULL,
    delivered_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    payload JSONB NOT NULL,
    late_alerted BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS dispatch_job_attachments (
    tenant_id TEXT NOT NULL,
    job_id TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    content_type TEXT NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL,
    uploaded_at TIMESTAMPTZ NOT NULL,
    data BYTEA NOT NULL,
    PRIMARY KEY (tenant_id, job_id, id)
);

CREATE TABLE IF NOT EXISTS job_offers (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL,
    offering_tenant_id TEXT NOT NULL,
    target_tenant_id TEXT NOT NULL,
    offered_rate_ngn NUMERIC NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    expires_at TIMESTAMPTZ NOT NULL,
    response_note TEXT NOT NULL DEFAULT '',
    responded_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    carrier_job_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS aggregator_relationships (
    id TEXT PRIMARY KEY,
    aggregator_tenant_id TEXT NOT NULL,
    operator_tenant_id TEXT NOT NULL DEFAULT '',
    invited_email TEXT NOT NULL DEFAULT '',
    types JSONB NOT NULL DEFAULT '[]',
    fee_rate_pct NUMERIC NOT NULL DEFAULT 0,
    regions JSONB NOT NULL DEFAULT '[]',
    status TEXT NOT NULL,
    ended_at TIMESTAMPTZ NULL,
    ended_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS operator_ratings (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL,
    rater_tenant_id TEXT NOT NULL,
    operator_tenant_id TEXT NOT NULL,
    value INT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS aggregator_settlements (
    id TEXT PRIMARY KEY,
    aggregator_tenant_id TEXT NOT NULL,
    operator_tenant_id TEXT NOT NULL,
    relationship_id TEXT NOT NULL,
    period_start TIMESTAMPTZ NOT NULL,
    period_end TIMESTAMPTZ NOT NULL,
    gross_earnings_ngn NUMERIC NOT NULL,
    fee_rate_pct_applied NUMERIC NOT NULL,
    aggregator_fee_ngn NUMERIC NOT NULL,
    net_payout_ngn NUMERIC NOT NULL,
    status TEXT NOT NULL,
    payment_reference TEXT NOT NULL DEFAULT '',
    paid_at TIMESTAMPTZ NULL,
    paid_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (aggregator_tenant_id, operator_tenant_id, period_start)
);

CREATE TABLE IF NOT EXISTS aggregator_activity (
    id TEXT PRIMARY KEY,
    aggregator_tenant_id TEXT NOT NULL,
    type TEXT NOT NULL,
    description TEXT NOT NULL,
    related_entity_type TEXT NOT NULL DEFAULT '',
    related_entity_id TEXT NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL
);

-- Columns added after the first release. On a current database these are
-- no-ops; on a database created by an older binary they bring the table up to
-- the definition above.
ALTER TABLE dispatch_jobs ADD COLUMN IF NOT EXISTS assigned_driver_phone TEXT NOT NULL DEFAULT '';
ALTER TABLE dispatch_jobs ADD COLUMN IF NOT EXISTS created_by TEXT NULL;
ALTER TABLE dispatch_jobs ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMPTZ NULL;
ALTER TABLE dispatch_jobs ADD COLUMN IF NOT EXISTS late_alerted BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE job_offers ADD COLUMN IF NOT EXISTS carrier_job_id TEXT NOT NULL DEFAULT '';

-- Ratings used to be one per job (job_id UNIQUE). They are now one per
-- operator and job, so the old single-column constraint has to go before the
-- composite unique index can be created.
ALTER TABLE operator_ratings DROP CONSTRAINT IF EXISTS operator_ratings_job_id_key;

CREATE INDEX IF NOT EXISTS idx_dispatch_jobs_tenant_created_at
    ON dispatch_jobs (tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_dispatch_jobs_tenant_status_created_at
    ON dispatch_jobs (tenant_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_dispatch_jobs_tenant_driver
    ON dispatch_jobs (tenant_id, assigned_driver_id)
    WHERE assigned_driver_id <> '';

CREATE INDEX IF NOT EXISTS idx_dispatch_jobs_tenant_vehicle
    ON dispatch_jobs (tenant_id, assigned_vehicle_id)
    WHERE assigned_vehicle_id <> '';

CREATE INDEX IF NOT EXISTS idx_job_offers_tenant_job ON job_offers (offering_tenant_id, job_id);
CREATE INDEX IF NOT EXISTS idx_job_offers_target_status ON job_offers (target_tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_job_offers_offering_status ON job_offers (offering_tenant_id, status);

-- Read by the expiry sweep: pending offers ordered by how soon they expire.
CREATE INDEX IF NOT EXISTS idx_job_offers_pending_expiry
    ON job_offers (expires_at)
    WHERE status = 'pending';

CREATE UNIQUE INDEX IF NOT EXISTS uq_job_offers_pending_job_target
    ON job_offers (offering_tenant_id, job_id, target_tenant_id)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_aggregator_relationships_aggregator ON aggregator_relationships (aggregator_tenant_id);
CREATE INDEX IF NOT EXISTS idx_aggregator_relationships_pair ON aggregator_relationships (aggregator_tenant_id, operator_tenant_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_operator_ratings_tenant_job ON operator_ratings (operator_tenant_id, job_id);
CREATE INDEX IF NOT EXISTS idx_operator_ratings_operator ON operator_ratings (operator_tenant_id);

CREATE INDEX IF NOT EXISTS idx_aggregator_settlements_aggregator ON aggregator_settlements (aggregator_tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_aggregator_activity_aggregator ON aggregator_activity (aggregator_tenant_id, occurred_at DESC);
