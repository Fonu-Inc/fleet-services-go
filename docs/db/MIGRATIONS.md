# Database migrations

Each service applies its own schema migrations at startup, from SQL files
embedded in the binary. Only the role that owns the tables can change them, so
there is no deployment job that needs broader rights.

- Engine: [goose](https://github.com/pressly/goose) (Provider API, SQL files).
- Files: `pkg/db/migrations/<service>/0000N_name.sql`, embedded by
  `pkg/db/migrations/embed.go`.
- Runner: `pkg/db/migrate.UpWithCallback`, called from `cmd/<service>/main.go`
  right after the Postgres ping. The migrations and the repositories'
  `EnsureSchema` calls run as one step under the same advisory lock.
- Ledger: one table per service, created by the service's role:
  `schema_migrations_dispatch`, `schema_migrations_notification`,
  `schema_migrations_tracking`.

`EnsureSchema` methods are still in the repositories and still run after the
migrations, inside the same lock (`UpWithCallback` calls them before releasing
it). They are a safety net for a database that already exists, not the place to
add schema: new tables and columns belong in a migration file.

With `DB_MIGRATE_ON_START=false` there is no migration run and therefore no
lock: `EnsureSchema` runs exactly as it did before migrations existed, so the
two replicas can execute its DDL at the same time again. That mode is an escape
hatch, not a steady state.

## Adding a migration

1. Create the next file, keeping the five-digit numeric prefix and a
   snake_case name, in the service's directory:

   ```bash
   pkg/db/migrations/dispatch/00003_add_job_notes.sql
   ```

2. Every file starts with `-- +goose Up`. There is no `Down` section: see the
   rules below.

   ```sql
   -- +goose Up
   ALTER TABLE dispatch_jobs ADD COLUMN IF NOT EXISTS notes TEXT NOT NULL DEFAULT '';
   ```

3. Make it idempotent and safe on a database that already has data:
   `CREATE TABLE IF NOT EXISTS`, `ADD COLUMN IF NOT EXISTS`,
   `CREATE INDEX IF NOT EXISTS`, and a `WHERE` clause on any `UPDATE`.
   Note the table still exists under its old `EnsureSchema` definition, so
   re-reading the relevant repository file is the fastest way to see it.

4. Add the same change to the corresponding `EnsureSchema` method so the two
   stay in step. The equivalence test fails if the migration and the code
   disagree, which is the point: it catches drift in either direction.

5. Run the tests:

   ```bash
   go test ./...            # unit tests, no database
   make test-db             # integration tests against throwaway containers
   ```

6. If the change is risky (a rewrite, a large index), see the two-step rule
   below before merging it.

## Rules

**Never edit an applied migration.** The ledger records a version, not a
checksum, so a database that already applied it will keep the old result and a
fresh database will not. Add a new file instead.

**Roll forward, do not roll back.** There is no `Down` section, and dropping a
column or table loses data that a rollback cannot restore. A bad migration is
fixed by a later migration, or by turning migrations off (below) and shipping a
fix.

**Risky changes take two steps.** During a rolling deploy the old and new code
run at the same time, and both see the same schema.

- Adding a column: add it nullable (or with a default), let both versions run,
  then enforce `NOT NULL` in a later migration once no code writes the old
  shape.
- Renaming or replacing a column or table: add the new one and write to both,
  deploy, backfill, switch reads, and only then remove the old one in a later
  release.
- Dropping anything: only after no version of the code still reads it.

**Large indexes are built by hand first.** `CREATE INDEX` (without
`CONCURRENTLY`) blocks writes for its whole duration, and `CONCURRENTLY` cannot
run inside the transaction goose wraps around a migration. So:

1. Build it manually against the database, outside a transaction:

   ```sql
   CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dispatch_jobs_notes ON dispatch_jobs (notes);
   ```

2. Then commit the migration with the plain, transactional statement:

   ```sql
   CREATE INDEX IF NOT EXISTS idx_dispatch_jobs_notes ON dispatch_jobs (notes);
   ```

On a database where step 1 already ran this is a no-op; on a fresh one it
builds the index in the migration.

**No `CREATE EXTENSION`.** The service roles are not superusers and do not own
the extensions. TimescaleDB is installed once by an administrator:

```sql
CREATE EXTENSION IF NOT EXISTS timescaledb;
```

The tracking baseline checks `pg_extension` and fails with that command in the
error message when it is missing.

`-- +goose NO TRANSACTION` is only for statements PostgreSQL refuses to run
inside a transaction (`CREATE INDEX CONCURRENTLY`, `VACUUM`, `ALTER TYPE ...
ADD VALUE` on older servers). Add a comment saying why.

**A data migration must not let one bad row fail the startup.** A cast on a
value read out of `payload` (or any text column) can raise: a value shaped like
a timestamp can still be `2026-13-45T25:61:61Z`. Wrap such casts in a helper
that catches the error and returns NULL, filter the statement with `... IS NOT
NULL`, and leave the row unchanged, which is what the old Go code did when it
logged and continued. `dispatch/00002` has the pattern
(`pg_temp.try_timestamptz`). Postgres accepts more date formats than Go's
RFC3339 parser, so a row the old code skipped may now be repaired; values
without a time zone offset are read as UTC, never in the session time zone.

## Table ownership

Postgres checks table ownership before it checks whether a column already
exists, so `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` fails with `must be owner
of table` on an admin-owned table even when the column is already there. The
service roles own their tables because they created them; a table created by an
administrator is the one case that breaks startup.

Before the first migration of a service, the runner reads the tables its
migration files create or alter, and fails with `schema_ownership_check_failed`
listing the existing tables this role does not own (and `migrate: <service>:
role ...` in the returned error) before anything is written. Tables that do not
exist yet are ignored: the service creates and owns them.

`db-access/main.sql` lives in the platform (TypeScript) repository, not in this
one, so ownership cannot be claimed from here. The notification tables that file
does not claim are `dead_letters`, `job_instruction_outcomes`,
`notification_preferences`, `platform_canned_replies`, `platform_ivr_prompts`,
`platform_sms_templates`, `platform_voice_calls`, `push_devices`, and dispatch's
`dispatch_job_attachments`. An administrator must run the statements below
(before the deploy, with the role each service connects as) if those tables
already exist and are owned by an admin role. Use the same `GRANT` statements
`main.sql` gives: ownership already gives the owner every privilege, so the
service needs no grant for itself, but other roles that `main.sql` grants the
tables to still need theirs.

```sql
BEGIN;
-- notification
ALTER TABLE dead_letters OWNER TO <notification_role>;
ALTER TABLE job_instruction_outcomes OWNER TO <notification_role>;
ALTER TABLE notification_preferences OWNER TO <notification_role>;
ALTER TABLE platform_canned_replies OWNER TO <notification_role>;
ALTER TABLE platform_ivr_prompts OWNER TO <notification_role>;
ALTER TABLE platform_sms_templates OWNER TO <notification_role>;
ALTER TABLE platform_voice_calls OWNER TO <notification_role>;
ALTER TABLE push_devices OWNER TO <notification_role>;
-- dispatch
ALTER TABLE dispatch_job_attachments OWNER TO <dispatch_role>;
COMMIT;
```

Every other table touched by the migrations (`dispatch_jobs`, `job_offers`,
`aggregator_relationships`, `operator_ratings`, `aggregator_settlements`,
`aggregator_activity`, `whatsapp_accounts`, `whatsapp_conversations`,
`whatsapp_conversation_messages`, `campaigns`, `campaign_recipients`,
`campaign_suppressions`, `notification_delivery_log`, `telemetry_samples`,
`tracking_quarantine`) is already claimed there. To check a real database
before deploying:

```sql
SELECT tablename, tableowner
FROM pg_tables
WHERE schemaname = 'public'
ORDER BY 2, 1;
```

## Timescale compression

The tracking baseline enables compression only when the hypertable does not
already compress. TimescaleDB refuses to change compression settings once a
hypertable has compressed chunks, so the baseline would otherwise fail on a
live database and roll back every statement before it. When compression is
already on, the baseline raises a `NOTICE`, keeps the operator's settings, and
still calls `add_compression_policy(..., if_not_exists => TRUE)`. Check the
current state before a tracking deploy:

```sql
SELECT compression_enabled
FROM timescaledb_information.hypertables
WHERE hypertable_name = 'telemetry_samples';

SELECT count(*) AS chunks,
       count(*) FILTER (WHERE is_compressed) AS compressed
FROM timescaledb_information.chunks
WHERE hypertable_name = 'telemetry_samples';
```

The Go `EnsureSchema` for tracking still issues the unconditional
`ALTER TABLE ... SET (timescaledb.compress, ...)` after the migrations. On a
hypertable with compressed chunks that statement fails; `EnsureSchema` logs
`telemetry_compress_skipped` and continues, and the compression policy is then
skipped too. It does not fail startup, and the migration (which runs first)
already attached the policy.

## Startup behaviour

| Service | On migration failure |
| --- | --- |
| dispatch, notification | Fatal: log `*_migrations_failed` and exit 1. |
| tracking | Log `tracking_migrations_failed` at error level and continue without telemetry history, as before. |

`DB_MIGRATE_ON_START` (default `true`) skips the run and logs
`migrations_disabled` with `race_protection=off` when set to `false`. That is
the escape hatch for a bad migration: it skips that run only. The `EnsureSchema`
safety net still runs right after it and can still apply its own DDL and data
fixes, so the schema is not frozen, but it does so without the advisory lock:
two replicas can run that DDL at the same time. Set it back once the fix is
out.

The runner pins one connection for the advisory lock and needs a second one to
execute the SQL, so the pool must allow at least two connections:
`DB_MAX_OPEN_CONNS` must be `2` or more (`0`, Go's unlimited, is fine). With
`1` and migrations enabled, `migrate.Up` fails at startup with an error naming
the setting instead of deadlocking.

## Concurrency

Two replicas start at the same time, and dispatch and notification share one
database. A run takes a session-level advisory lock on a pinned connection, so
the replicas serialise; the waiter blocks for up to `DB_MIGRATE_LOCK_TIMEOUT`
(default `5m`) and then fails instead of hanging. The timeout must be a Go
duration greater than zero; `0`, a negative value, or an unparsable value fails
startup at config validation.

A wait longer than three seconds logs `waiting_for_migration_lock` with
`lock_id` and `waited_ms` every few seconds, so a startup queued behind the
other service's data migration is visible in the logs. Dispatch and notification
share the lock, so a slow `dispatch/00002` makes notification wait rather than
run its own DDL alongside it.

### Kubernetes startup probe

Migrations and `EnsureSchema` run before the HTTP server starts, so a migration
wait longer than the probe budget makes Kubernetes restart a pod that was only
waiting. Give the startup probe a budget (`failureThreshold * periodSeconds`)
larger than `DB_MIGRATE_LOCK_TIMEOUT` plus the expected migration time:

```yaml
startupProbe:
  httpGet:
    path: /dispatch/health   # /notify/health or /tracking/health per service
    port: http               # named container port: 3005, 3003, or 3004 per service
  periodSeconds: 10
  timeoutSeconds: 3
  failureThreshold: 48       # 480s > 5m lock timeout + expected migration time
```

The budgets of the shared database's two services should match; a probe that
gives up earlier turns a lock wait into a restart loop. The manifests under
`deploy/k8s/{dispatch,notification,tracking}/deployment.yaml` use this probe
with each service's existing health endpoint and named HTTP port.

Lock ids are constants in `pkg/db/migrate/migrate.go`:

| Constant | Key | Used by |
| --- | --- | --- |
| `LockIDSharedPostgres` | `8246113070002` | dispatch and notification (same database) |
| `LockIDTimescale` | `8246113070003` | tracking (its own TimescaleDB database) |

The TypeScript services use `8246113070001` for their own migrations. Keep new
keys distinct from all three; advisory locks are per database, but a shared key
across services in one database would make unrelated runs wait on each other.

Each applied migration is logged as `migration_applied` with `version`, `name`
and `duration_ms`; a run with nothing to do logs `migrations_none_pending`.

## Testing

```bash
make test-db
```

This starts a pinned `postgres` container and a pinned `timescale/timescaledb`
container on random local ports, runs `go test -tags integration ./pkg/db/...`
with `MIGRATION_TEST_PG_DSN` and `MIGRATION_TEST_TIMESCALE_DSN` pointing at
them, and removes both containers. The tests only ever read those two
variables: they never fall back to `POSTGRES_*` / `TIMESCALE_*`, because they
create and drop databases.

The integration tests (build tag `integration`, so plain `go test ./...` skips
them) cover:

| Test | What it pins down |
| --- | --- |
| `TestEquivalence` | A database built by `EnsureSchema` and one built by the migrations have the same columns, constraints and indexes. |
| `TestIdempotent` | A second run changes neither the schema nor the ledger. |
| `TestExistingDatabase` | Existing rows survive; the ledger is populated; the one-off repairs in `dispatch/00002` fix the rows that need it and skip a row whose `occurred_at` does not parse. |
| `TestConcurrentMigrations` | Four concurrent callers all succeed and each version is recorded once. |
| `TestConcurrentStartupCallback` | Four concurrent full startups (migrations plus a callback standing in for `EnsureSchema`) all succeed, and the callbacks never overlap. |
| `TestLockTimeout` | A second replica waits for the lock, then fails on `lock_timeout` without leaving the short timeout on the pooled connection. |
| `TestLockWaitSucceedsAfterRelease` | A replica that is waiting when the holder releases the lock proceeds and applies the migrations. |
| `TestOwnershipPreflight` | A table owned by another role fails the preflight before the ledger exists, naming the table and the fix; after the ownership change the same run passes. |
| `TestLeastPrivilege` | A non-superuser role that owns the database can run the migrations. |
| `TestTimescale` | The hypertable, compression and retention policies exist; a database without the extension fails with the admin command. |
| `TestTimescaleCompressedHypertable` | A hypertable that is already compressed, with custom settings, migrates without changing the settings or losing the compressed chunk. |
| `TestDeliveredAtBadTimestamps` | Rows whose `occurred_at` is `2026-13-45T25:61:61Z`, `2026-02-30T10:00:00Z` or `not-a-date` are skipped unchanged; a valid value is stamped. |

To point the tests at your own throwaway server instead:

```bash
MIGRATION_TEST_PG_DSN='postgres://user:pass@127.0.0.1:5432/test?sslmode=disable' \
MIGRATION_TEST_TIMESCALE_DSN='postgres://user:pass@127.0.0.1:5433/telemetry?sslmode=disable' \
go test -tags integration ./pkg/db/...
```

## Comparing staging with the migrations

Before the first rollout, compare the real schema with what the migrations
produce. Run this read-only query against staging (as any role that can read
the catalog) and again against a database built by the `EnsureSchema` methods
or by `make test-db`, then diff the two outputs:

```sql
SELECT 'column' AS kind,
       c.relname || '.' || a.attname AS object,
       format_type(a.atttypid, a.atttypmod) || ' notnull=' || a.attnotnull ||
       ' default=' || COALESCE(pg_get_expr(d.adbin, d.adrelid), '') AS detail
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
  AND a.attnum > 0 AND NOT a.attisdropped
  AND c.relname NOT LIKE 'schema_migrations_%'

UNION ALL

SELECT 'constraint', conrelid::regclass::text || '.' || conname,
       contype::text || ' ' || pg_get_constraintdef(oid)
FROM pg_constraint
WHERE connamespace = 'public'::regnamespace
  AND conrelid::regclass::text NOT LIKE 'schema_migrations_%'

UNION ALL

SELECT 'index', tablename || '.' || indexname,
       regexp_replace(indexdef, '^.* USING ', 'USING ')
FROM pg_indexes
WHERE schemaname = 'public' AND tablename NOT LIKE 'schema_migrations_%'

ORDER BY kind, object;
```

Note that the first run on staging is not purely additive: the dispatch
baseline does `DROP CONSTRAINT IF EXISTS operator_ratings_job_id_key` (an old
single-rating-per-job constraint the code already drops on every boot) and
`dispatch/00002` rewrites rows that still hold legacy priority values or a
missing `delivered_at`. Both are what the current code already does on startup;
the migration just does it once, under the lock.

## Staging checklist

1. **Ownership, before deploying.** Run the `pg_tables` query above and compare
   it with the table list in this document. Apply the `ALTER TABLE ... OWNER TO`
   statements (and any grant `main.sql` gives) for every service table owned by
   an admin role. The first deployment fails at startup with
   `schema_ownership_check_failed` otherwise.
2. **Compression, before deploying tracking.** Record
   `compression_enabled` and the chunk / compressed-chunk counts for
   `telemetry_samples`. A migration over an already-compressed hypertable keeps
   the existing settings; numbers that change across the deploy are worth
   investigating.
3. **Capture the before-state** with the catalog query above and the repair
   counts in the pull request.
4. **Deploy notification and dispatch together.** They share the lock, so it is
   normal for one to log `waiting_for_migration_lock` while the other runs; note
   the `waited_ms` value and compare it with `DB_MIGRATE_LOCK_TIMEOUT`. Restart
   both pods of each service together (rather than one at a time) so the lock
   wait and any `deadlock detected` message appear in a single rollout, then
   grep both services' logs for `deadlock detected` and for
   `schema_ownership_check_failed`.
5. **Watch the migration logs.** One replica logs `migrations_start` then
   `migration_applied`; the other waits or logs `migrations_none_pending`.
6. **Confirm the ledger and health endpoints,** and re-run the catalog query:
   expect no differences apart from the rows `00002` intentionally repairs.
   Tracking should still log `telemetry_store_ready`.

If a pod restarts while the migration is still running, check the startup probe
budget above before assuming the migration failed: the pod may only have run out
of probe time.
