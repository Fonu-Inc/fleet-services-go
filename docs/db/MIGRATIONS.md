# Database migrations

Each service applies its own schema migrations at startup, from SQL files
embedded in the binary. Only the role that owns the tables can change them, so
there is no deployment job that needs broader rights.

- Engine: [goose](https://github.com/pressly/goose) (Provider API, SQL files).
- Files: `pkg/db/migrations/<service>/0000N_name.sql`, embedded by
  `pkg/db/migrations/embed.go`.
- Runner: `pkg/db/migrate.Up`, called from `cmd/<service>/main.go` right after
  the Postgres ping and before the first `EnsureSchema`.
- Ledger: one table per service, created by the service's role:
  `schema_migrations_dispatch`, `schema_migrations_notification`,
  `schema_migrations_tracking`.

`EnsureSchema` methods are still in the repositories and still run after the
migrations. They are a safety net for a database that already exists, not the
place to add schema: new tables and columns belong in a migration file.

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

## Startup behaviour

| Service | On migration failure |
| --- | --- |
| dispatch, notification | Fatal: log `*_migrations_failed` and exit 1. |
| tracking | Log `tracking_migrations_failed` at error level and continue without telemetry history, as before. |

`DB_MIGRATE_ON_START` (default `true`) skips the run and logs
`migrations_disabled` when set to `false`. That is the escape hatch for a bad
migration: it skips that run only. The `EnsureSchema` safety net still runs
right after it and can still apply its own DDL and data fixes, so the schema is
not frozen. Set it back once the fix is out.

The runner pins one connection for the advisory lock and needs a second one to
execute the SQL, so the pool must allow at least two connections:
`DB_MAX_OPEN_CONNS` must be `2` or more (`0`, Go's unlimited, is fine). With
`1` and migrations enabled, `migrate.Up` fails at startup with an error naming
the setting instead of deadlocking.

## Concurrency

Two replicas start at the same time, and dispatch and notification share one
database. A run takes a session-level advisory lock on a pinned connection, so
the replicas serialise; the waiter blocks for up to
`lock_timeout` (60s by default) and then fails instead of hanging.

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
| `TestLockTimeout` | A second replica waits for the lock, then fails on `lock_timeout` without leaving the short timeout on the pooled connection. |
| `TestLeastPrivilege` | A non-superuser role that owns the database can run the migrations. |
| `TestTimescale` | The hypertable, compression and retention policies exist; a database without the extension fails with the admin command. |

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
