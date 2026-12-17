//go:build integration

package migrate_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	dispatchinfra "github.com/truckmoov/services-go/internal/dispatch/infrastructure"
	notificationinfra "github.com/truckmoov/services-go/internal/notification/infrastructure"
	trackinginfra "github.com/truckmoov/services-go/internal/tracking/infrastructure"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
)

const (
	pgDSNEnv        = "MIGRATION_TEST_PG_DSN"
	timescaleDSNEnv = "MIGRATION_TEST_TIMESCALE_DSN"
)

// schemaEnsurer is the only thing these tests need from a repository: the
// EnsureSchema method that still runs at startup as a safety net.
type schemaEnsurer interface {
	EnsureSchema(context.Context) error
}

func testContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 3*time.Minute)
}

func testLogger(t *testing.T) *slog.Logger {
	t.Helper()
	return slog.New(slog.NewTextHandler(&testWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

type testWriter struct{ t *testing.T }

func (w *testWriter) Write(p []byte) (int, error) {
	// Migration logs are the first thing to read when one of these fails.
	w.t.Logf("%s", strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// envDSN reads a test-only connection string. It never falls back to the
// service's own POSTGRES_* / TIMESCALE_* values: these tests create and drop
// databases, and must never be pointed at anything but a throwaway server.
func envDSN(t *testing.T, key string) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(key))
	if dsn == "" {
		t.Skipf("%s is not set; run make test-db", key)
	}
	return dsn
}

func openDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open %s: %v", redact(dsn), err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(10)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	return db
}

// redact keeps passwords out of test output.
func redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "test database"
	}
	if u.User != nil {
		u.User = url.UserPassword(u.User.Username(), "***")
	}
	return u.String()
}

func dsnFor(base, database, user, password string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u.Path = "/" + database
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String(), nil
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func scratchName(t *testing.T) string {
	t.Helper()
	// Postgres identifiers are lower-cased; keep it short and unique per run.
	return fmt.Sprintf("mig_test_%d_%d", time.Now().UnixNano()%1_000_000_000, rand.Intn(10_000))
}

// newScratchDatabase creates a database on the throwaway server and drops it
// when the test ends. When owner is set the database is owned by that role,
// which is how production looks: the service's role owns its schema.
func newScratchDatabase(t *testing.T, adminDSN, owner string) string {
	t.Helper()
	return newScratchDatabaseFromTemplate(t, adminDSN, owner, "")
}

// newScratchDatabaseFromTemplate creates the database from the given template.
// The TimescaleDB image installs the extension in template1, so the only way to
// get a database without it is template0.
func newScratchDatabaseFromTemplate(t *testing.T, adminDSN, owner, template string) string {
	t.Helper()
	name := scratchName(t)
	admin := openDB(t, adminDSN)
	ctx, cancel := testContext(t)
	defer cancel()

	if owner != "" {
		mustExec(ctx, t, admin, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD 'test'", quoteIdent(owner)))
	}
	create := fmt.Sprintf("CREATE DATABASE %s", quoteIdent(name))
	if owner != "" {
		create += " OWNER " + quoteIdent(owner)
	}
	if template != "" {
		create += " TEMPLATE " + quoteIdent(template)
	}
	mustExec(ctx, t, admin, create)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// FORCE disconnects the pools these tests left behind.
		if _, err := admin.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", quoteIdent(name))); err != nil {
			t.Logf("drop test database %s: %v", name, err)
		}
		if owner != "" {
			if _, err := admin.ExecContext(ctx, fmt.Sprintf("DROP ROLE IF EXISTS %s", quoteIdent(owner))); err != nil {
				t.Logf("drop test role %s: %v", owner, err)
			}
		}
	})

	dsn, err := dsnFor(adminDSN, name, "", "")
	if err != nil {
		t.Fatalf("build dsn for %s: %v", name, err)
	}
	return dsn
}

func mustExec(ctx context.Context, t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", firstLine(query), err)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ensureDispatchSchema and ensureNotificationSchema are the production
// EnsureSchema calls, in the order cmd/dispatch and cmd/notification make them.
func ensureDispatchSchema(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	repos := []schemaEnsurer{
		dispatchinfra.NewPostgresJobRepository(db),
		dispatchinfra.NewPostgresJobOfferRepository(db),
		dispatchinfra.NewPostgresAggregatorRelationshipRepository(db),
		dispatchinfra.NewPostgresOperatorRatingRepository(db),
		dispatchinfra.NewPostgresSettlementRepository(db),
		dispatchinfra.NewPostgresAggregatorActivityRepository(db),
	}
	for _, repo := range repos {
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatalf("%T.EnsureSchema: %v", repo, err)
		}
	}
}

func ensureNotificationSchema(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	repos := []schemaEnsurer{
		notificationinfra.NewPostgresWhatsAppConversationRepository(db),
		notificationinfra.NewPostgresWhatsAppAccountRepository(db),
		notificationinfra.NewPostgresNotificationPreferencesRepository(db),
		notificationinfra.NewPostgresCampaignRepository(db),
		notificationinfra.NewPostgresSuppressionRepository(db),
		notificationinfra.NewPostgresDeadLetterRepository(db),
		notificationinfra.NewPostgresDeliveryLogRepository(db),
		notificationinfra.NewPostgresInstructionOutcomeRepository(db),
		notificationinfra.NewPostgresSMSTemplateRepository(db),
		notificationinfra.NewPostgresVoiceRepository(db),
		notificationinfra.NewPostgresPushDeviceRepository(db),
	}
	for _, repo := range repos {
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatalf("%T.EnsureSchema: %v", repo, err)
		}
	}
}

func ensureTrackingSchema(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(&testWriter{t: t}, nil))
	repos := []schemaEnsurer{
		trackinginfra.NewTimescaleTelemetryRepository(db, log, 90),
		trackinginfra.NewPostgresQuarantineRepository(db),
		trackinginfra.NewPostgresPlaceNameRepository(db),
	}
	for _, repo := range repos {
		if err := repo.EnsureSchema(ctx); err != nil {
			t.Fatalf("%T.EnsureSchema: %v", repo, err)
		}
	}
}

func mustMigrate(ctx context.Context, t *testing.T, db *sql.DB, service string, fsys fs.FS, lockID int64) {
	t.Helper()
	if err := migrate.Up(ctx, db, service, fsys, migrate.Options{LockID: lockID, Logger: testLogger(t)}); err != nil {
		t.Fatalf("%s migrations: %v", service, err)
	}
}

func ledgerVersions(ctx context.Context, t *testing.T, db *sql.DB, table string) []int64 {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT version_id FROM %s WHERE is_applied ORDER BY version_id", quoteIdent(table)))
	if err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	defer rows.Close()
	var versions []int64
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	return versions
}

// ---------------------------------------------------------------- catalog

type catalogSnapshot struct {
	columns     map[string]string
	constraints map[string]string
	indexes     map[string]string
}

const notLedger = `NOT LIKE 'schema_migrations_%'`

func snapshotCatalog(ctx context.Context, t *testing.T, db *sql.DB) catalogSnapshot {
	t.Helper()
	snapshot := catalogSnapshot{
		columns:     map[string]string{},
		constraints: map[string]string{},
		indexes:     map[string]string{},
	}

	columnRows, err := db.QueryContext(ctx, `
SELECT c.relname || '.' || a.attname,
       format_type(a.atttypid, a.atttypmod),
       a.attnotnull,
       COALESCE(pg_get_expr(d.adbin, d.adrelid), '')
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = 'public'
  AND c.relkind IN ('r', 'p')
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND c.relname `+notLedger+`
ORDER BY 1`)
	if err != nil {
		t.Fatalf("read columns: %v", err)
	}
	defer columnRows.Close()
	for columnRows.Next() {
		var name, dataType, defaultValue string
		var notNull bool
		if err := columnRows.Scan(&name, &dataType, &notNull, &defaultValue); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		snapshot.columns[name] = fmt.Sprintf("%s|notnull=%t|default=%s", dataType, notNull, defaultValue)
	}
	if err := columnRows.Err(); err != nil {
		t.Fatalf("read columns: %v", err)
	}

	constraintRows, err := db.QueryContext(ctx, `
SELECT conrelid::regclass::text || '.' || conname, contype::text, pg_get_constraintdef(oid)
FROM pg_constraint
WHERE connamespace = 'public'::regnamespace
  AND conrelid::regclass::text `+notLedger+`
ORDER BY 1`)
	if err != nil {
		t.Fatalf("read constraints: %v", err)
	}
	defer constraintRows.Close()
	for constraintRows.Next() {
		var name, kind, definition string
		if err := constraintRows.Scan(&name, &kind, &definition); err != nil {
			t.Fatalf("scan constraint: %v", err)
		}
		snapshot.constraints[name] = kind + "|" + definition
	}
	if err := constraintRows.Err(); err != nil {
		t.Fatalf("read constraints: %v", err)
	}

	indexRows, err := db.QueryContext(ctx, `
SELECT tablename || '.' || indexname, indexdef
FROM pg_indexes
WHERE schemaname = 'public'
  AND tablename `+notLedger+`
ORDER BY 1`)
	if err != nil {
		t.Fatalf("read indexes: %v", err)
	}
	defer indexRows.Close()
	for indexRows.Next() {
		var name, definition string
		if err := indexRows.Scan(&name, &definition); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		snapshot.indexes[name] = normalizeDefinition(definition)
	}
	if err := indexRows.Err(); err != nil {
		t.Fatalf("read indexes: %v", err)
	}

	return snapshot
}

// normalizeDefinition removes the differences that do not change what an index
// does: the schema qualification and whitespace layout.
func normalizeDefinition(definition string) string {
	definition = strings.ReplaceAll(definition, "public.", "")
	return strings.Join(strings.Fields(definition), " ")
}

func diffCatalogs(want, got catalogSnapshot) []string {
	var diffs []string
	diff := func(kind string, want, got map[string]string) {
		keys := map[string]struct{}{}
		for key := range want {
			keys[key] = struct{}{}
		}
		for key := range got {
			keys[key] = struct{}{}
		}
		sorted := make([]string, 0, len(keys))
		for key := range keys {
			sorted = append(sorted, key)
		}
		sort.Strings(sorted)
		for _, key := range sorted {
			wantValue, inWant := want[key]
			gotValue, inGot := got[key]
			switch {
			case !inGot:
				diffs = append(diffs, fmt.Sprintf("%s %s: only in EnsureSchema: %s", kind, key, wantValue))
			case !inWant:
				diffs = append(diffs, fmt.Sprintf("%s %s: only in migrations: %s", kind, key, gotValue))
			case wantValue != gotValue:
				diffs = append(diffs, fmt.Sprintf("%s %s:\n  EnsureSchema: %s\n  migrations:   %s", kind, key, wantValue, gotValue))
			}
		}
	}
	diff("column", want.columns, got.columns)
	diff("constraint", want.constraints, got.constraints)
	diff("index", want.indexes, got.indexes)
	return diffs
}

func compareCatalogs(t *testing.T, want, got catalogSnapshot) {
	t.Helper()
	diffs := diffCatalogs(want, got)
	if len(diffs) == 0 {
		return
	}
	t.Fatalf("migrations do not reproduce the EnsureSchema schema (%d differences):\n%s",
		len(diffs), strings.Join(diffs, "\n"))
}

// requireTables keeps the equivalence test honest: two empty catalogs would
// differ in nothing at all.
func requireTables(t *testing.T, snapshot catalogSnapshot, tables ...string) {
	t.Helper()
	found := map[string]bool{}
	for column := range snapshot.columns {
		found[strings.SplitN(column, ".", 2)[0]] = true
	}
	for _, table := range tables {
		if !found[table] {
			t.Fatalf("catalog snapshot has no columns for %s; the comparison would be vacuous", table)
		}
	}
}

var dispatchTables = []string{
	"dispatch_jobs",
	"dispatch_job_attachments",
	"job_offers",
	"aggregator_relationships",
	"operator_ratings",
	"aggregator_settlements",
	"aggregator_activity",
}

var notificationTables = []string{
	"whatsapp_accounts",
	"whatsapp_conversations",
	"whatsapp_conversation_messages",
	"platform_canned_replies",
	"notification_preferences",
	"campaigns",
	"campaign_recipients",
	"campaign_suppressions",
	"dead_letters",
	"notification_delivery_log",
	"job_instruction_outcomes",
	"platform_sms_templates",
	"platform_ivr_prompts",
	"platform_voice_calls",
	"push_devices",
}

// ---------------------------------------------------------------- tests

// TestEquivalence is the guard against drift: one database built by the
// EnsureSchema methods, one by the migrations, compared in the catalog.
func TestEquivalence(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	ensureDB := openDB(t, newScratchDatabase(t, base, ""))
	ensureDispatchSchema(ctx, t, ensureDB)
	ensureNotificationSchema(ctx, t, ensureDB)

	migrateDB := openDB(t, newScratchDatabase(t, base, ""))
	mustMigrate(ctx, t, migrateDB, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, migrateDB, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)

	ensureSnapshot := snapshotCatalog(ctx, t, ensureDB)
	migratedSnapshot := snapshotCatalog(ctx, t, migrateDB)
	tables := append(append([]string{}, dispatchTables...), notificationTables...)
	requireTables(t, ensureSnapshot, tables...)
	requireTables(t, migratedSnapshot, tables...)
	compareCatalogs(t, ensureSnapshot, migratedSnapshot)

	// The comparison itself has to be able to fail; otherwise everything above
	// passes by doing nothing.
	probeDB := openDB(t, newScratchDatabase(t, base, ""))
	mustMigrate(ctx, t, probeDB, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, probeDB, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)
	mustExec(ctx, t, probeDB, `ALTER TABLE dispatch_jobs DROP COLUMN late_alerted`)
	mustExec(ctx, t, probeDB, `DROP INDEX idx_job_offers_pending_expiry`)
	mustExec(ctx, t, probeDB, `ALTER TABLE push_devices ALTER COLUMN platform TYPE VARCHAR(32)`)
	diffs := diffCatalogs(migratedSnapshot, snapshotCatalog(ctx, t, probeDB))
	for _, expected := range []string{"column dispatch_jobs.late_alerted", "index job_offers.idx_job_offers_pending_expiry", "column push_devices.platform"} {
		if !containsSubstring(diffs, expected) {
			t.Errorf("catalog comparison did not report %q; differences were: %v", expected, diffs)
		}
	}
}

func containsSubstring(values []string, substring string) bool {
	for _, value := range values {
		if strings.Contains(value, substring) {
			return true
		}
	}
	return false
}

// TestIdempotent proves a restart, or a replica that loses the race, is a no-op.
func TestIdempotent(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))
	mustMigrate(ctx, t, db, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, db, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)

	dispatchBefore := ledgerVersions(ctx, t, db, "schema_migrations_dispatch")
	notificationBefore := ledgerVersions(ctx, t, db, "schema_migrations_notification")
	catalogBefore := snapshotCatalog(ctx, t, db)

	mustMigrate(ctx, t, db, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, db, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)

	dispatchAfter := ledgerVersions(ctx, t, db, "schema_migrations_dispatch")
	notificationAfter := ledgerVersions(ctx, t, db, "schema_migrations_notification")
	if fmt.Sprint(dispatchBefore) != fmt.Sprint(dispatchAfter) {
		t.Errorf("dispatch ledger changed on the second run: %v -> %v", dispatchBefore, dispatchAfter)
	}
	if fmt.Sprint(notificationBefore) != fmt.Sprint(notificationAfter) {
		t.Errorf("notification ledger changed on the second run: %v -> %v", notificationBefore, notificationAfter)
	}
	// The dispatch baseline is 00001 plus the one-off data repairs in 00002.
	if want := []int64{0, 1, 2}; fmt.Sprint(dispatchBefore) != fmt.Sprint(want) {
		t.Errorf("dispatch ledger is %v, want %v", dispatchBefore, want)
	}
	if want := []int64{0, 1}; fmt.Sprint(notificationBefore) != fmt.Sprint(want) {
		t.Errorf("notification ledger is %v, want %v", notificationBefore, want)
	}
	compareCatalogs(t, catalogBefore, snapshotCatalog(ctx, t, db))
}

// TestExistingDatabase mirrors a deployment: tables already exist and hold rows.
func TestExistingDatabase(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))
	ensureDispatchSchema(ctx, t, db)
	ensureNotificationSchema(ctx, t, db)

	seed := func(query string, args ...any) { mustExec(ctx, t, db, query, args...) }
	seed(`INSERT INTO dispatch_jobs (tenant_id, id, reference, status, priority, pickup_address, dropoff_address,
        cargo_type, cargo_description, assigned_driver_id, assigned_driver_phone, assigned_vehicle_id, created_by,
        deadline, delivered_at, created_at, updated_at, payload, late_alerted)
	VALUES ('tenant-a', 'job-normal', 'REF-1', 'in_progress', 'high', 'Ikeja', 'Lekki', 'general', 'cement',
	        'driver-1', '+2348000000001', 'vehicle-1', 'ops@example.com', '2026-02-01T00:00:00Z', NULL,
	        '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', '{"id":"job-normal","priority":"high"}', FALSE)`)
	seed(`INSERT INTO dispatch_jobs (tenant_id, id, reference, status, priority, pickup_address, dropoff_address,
        cargo_type, cargo_description, assigned_driver_id, assigned_driver_phone, assigned_vehicle_id, created_by,
        deadline, delivered_at, created_at, updated_at, payload, late_alerted)
	VALUES ('tenant-a', 'job-delivered', 'REF-2', 'delivered', 'low', 'Ikeja', 'Lekki', '', '',
	        'driver-1', '+2348000000001', 'vehicle-1', '', NULL, '2026-01-03T04:05:06Z',
	        '2026-01-01T00:00:00Z', '2026-01-03T04:05:06Z', '{"id":"job-delivered","priority":"low"}', TRUE)`)
	// A delivery whose timeline records an occurred_at that is not a
	// timestamp. Nothing may be derived from it: the row is skipped.
	seed(`INSERT INTO dispatch_jobs (tenant_id, id, reference, status, priority, pickup_address, dropoff_address,
        cargo_type, cargo_description, assigned_driver_id, assigned_driver_phone, assigned_vehicle_id, created_by,
        deadline, delivered_at, created_at, updated_at, payload, late_alerted)
	VALUES ('tenant-a', 'job-garbage', 'REF-4', 'delivered', 'high', 'Ikeja', 'Lekki', '', '',
	        '', '', '', '', NULL, NULL, '2025-12-01T00:00:00Z', '2025-12-02T00:00:00Z',
	        '{"id":"job-garbage","priority":"high","timeline":[
	            {"id":"e1","type":"job_status_updated","summary":"delivered","occurred_at":"not-a-timestamp","metadata":{"to_status":"delivered"}}
	         ]}', FALSE)`)
	// A row written by an old binary: priority still 'critical' and no
	// delivered_at, but the payload timeline knows when it was delivered.
	seed(`INSERT INTO dispatch_jobs (tenant_id, id, reference, status, priority, pickup_address, dropoff_address,
        cargo_type, cargo_description, assigned_driver_id, assigned_driver_phone, assigned_vehicle_id, created_by,
        deadline, delivered_at, created_at, updated_at, payload, late_alerted)
	VALUES ('tenant-a', 'job-legacy', 'REF-3', 'delivered', 'critical', 'Ikeja', 'Lekki', '', '',
	        '', '', '', '', NULL, NULL, '2025-12-01T00:00:00Z', '2025-12-02T00:00:00Z',
	        '{"id":"job-legacy","priority":"critical","timeline":[
	            {"id":"e1","type":"job_status_updated","summary":"dispatched","occurred_at":"2025-12-02T01:02:03.400Z","metadata":{"to_status":"picked_up"}},
	            {"id":"e2","type":"driver_status_confirmed","summary":"delivered","occurred_at":"2025-12-02T09:08:07Z","metadata":{"requested_status":"delivered","to_status":"delivered"}}
	         ]}', FALSE)`)

	seed(`INSERT INTO job_offers (id, job_id, offering_tenant_id, target_tenant_id, offered_rate_ngn, status,
        expires_at, response_note, responded_at, created_at, updated_at, carrier_job_id)
	VALUES ('offer-1', 'job-normal', 'tenant-a', 'tenant-b', 125000.50, 'accepted', '2026-01-05T00:00:00Z',
	        'ok', '2026-01-04T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-04T00:00:00Z', 'carrier-9')`)

	seed(`INSERT INTO campaigns (id, tenant_id, name, channels, bodies, template_name, status, scheduled_for,
        created_at, updated_at, consecutive_refusals)
	VALUES ('campaign-1', 'tenant-a', 'Wake up', '["sms"]', '{"sms":"hello"}', 'tpl', 'scheduled',
	        '2026-02-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', 2)`)

	rowJSON := func(query string) string {
		t.Helper()
		var value string
		if err := db.QueryRowContext(ctx, query).Scan(&value); err != nil {
			t.Fatalf("%s: %v", firstLine(query), err)
		}
		return value
	}
	jobsBefore := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM dispatch_jobs t WHERE t.id <> 'job-legacy'`)
	offersBefore := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM job_offers t`)
	campaignsBefore := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM campaigns t`)

	mustMigrate(ctx, t, db, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, db, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)

	if after := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM dispatch_jobs t WHERE t.id <> 'job-legacy'`); after != jobsBefore {
		t.Errorf("existing dispatch_jobs rows changed:\n before: %s\n after:  %s", jobsBefore, after)
	}
	if after := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM job_offers t`); after != offersBefore {
		t.Errorf("existing job_offers rows changed:\n before: %s\n after:  %s", offersBefore, after)
	}
	if after := rowJSON(`SELECT COALESCE(json_agg(t ORDER BY t.id), '[]')::text FROM campaigns t`); after != campaignsBefore {
		t.Errorf("existing campaigns rows changed:\n before: %s\n after:  %s", campaignsBefore, after)
	}

	// The one-off repairs in 00002: the legacy row is brought up to date, and
	// only rows that needed it are touched.
	var priority, deliveredAt, payloadPriority, payloadDeliveredAt string
	if err := db.QueryRowContext(ctx, `SELECT priority, to_char(delivered_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	        payload->>'priority', payload->>'delivered_at'
	    FROM dispatch_jobs WHERE tenant_id = 'tenant-a' AND id = 'job-legacy'`).
		Scan(&priority, &deliveredAt, &payloadPriority, &payloadDeliveredAt); err != nil {
		t.Fatalf("read repaired legacy row: %v", err)
	}
	if priority != "urgent" {
		t.Errorf("legacy priority = %q, want urgent", priority)
	}
	if deliveredAt != "2025-12-02T09:08:07Z" {
		t.Errorf("legacy delivered_at = %q, want 2025-12-02T09:08:07Z", deliveredAt)
	}
	if payloadPriority != "urgent" {
		t.Errorf("legacy payload priority = %q, want urgent", payloadPriority)
	}
	if payloadDeliveredAt != "2025-12-02T09:08:07Z" {
		t.Errorf("legacy payload delivered_at = %q, want 2025-12-02T09:08:07Z", payloadDeliveredAt)
	}

	// The unparsable timeline entry must not have failed the migration nor
	// stamped anything: it is skipped, like an entry the Go backfill cannot
	// decode.
	var garbageDeliveredAt sql.NullTime
	var garbagePayloadDeliveredAt string
	if err := db.QueryRowContext(ctx, `
	    SELECT delivered_at, COALESCE(payload->>'delivered_at', '')
	    FROM dispatch_jobs WHERE tenant_id = 'tenant-a' AND id = 'job-garbage'`).
		Scan(&garbageDeliveredAt, &garbagePayloadDeliveredAt); err != nil {
		t.Fatalf("read skipped row: %v", err)
	}
	if garbageDeliveredAt.Valid || garbagePayloadDeliveredAt != "" {
		t.Errorf("row with unparsable occurred_at was changed: delivered_at=%v payload.delivered_at=%q",
			garbageDeliveredAt, garbagePayloadDeliveredAt)
	}

	if got := ledgerVersions(ctx, t, db, "schema_migrations_dispatch"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2}) {
		t.Errorf("dispatch ledger after migrating an existing database = %v", got)
	}
}

// TestLockTimeout is the give-up path: a replica waits for another replica's
// run, and when the wait exceeds lock_timeout it fails instead of hanging, and
// leaves the connection it borrowed without the short timeout.
func TestLockTimeout(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	// Advisory locks are per database, so both pools point at the same one.
	dsn := newScratchDatabase(t, base, "")
	holderDB := openDB(t, dsn)
	waiterDB := openDB(t, dsn)

	// One session holds the lock for the whole test, the way a running
	// migration run does.
	holder, err := holderDB.Conn(ctx)
	if err != nil {
		t.Fatalf("pin holder connection: %v", err)
	}
	defer func() {
		_, _ = holder.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", migrate.LockIDSharedPostgres)
		_ = holder.Close()
	}()
	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", migrate.LockIDSharedPostgres); err != nil {
		t.Fatalf("hold advisory lock: %v", err)
	}

	// The lock is the first thing the runner does, and it fails there, so this
	// pool only ever opens the one connection goose pinned.
	waiterDB.SetMaxOpenConns(2)
	err = migrate.Up(ctx, waiterDB, "dispatch", migrations.Dispatch(), migrate.Options{
		LockID:      migrate.LockIDSharedPostgres,
		LockTimeout: 250 * time.Millisecond,
		Logger:      testLogger(t),
	})
	if err == nil {
		t.Fatal("migrations succeeded while another session held the advisory lock")
	}
	if !strings.Contains(err.Error(), "advisory lock") {
		t.Errorf("error does not name the advisory lock: %v", err)
	}
	// 55P03 (lock_not_available) is what lock_timeout raises.
	if !strings.Contains(err.Error(), "55P03") {
		t.Errorf("error does not look like a lock timeout: %v", err)
	}
	if stats := waiterDB.Stats(); stats.InUse != 0 || stats.OpenConnections != 1 {
		t.Fatalf("after the failed run the pool holds %d connections with %d in use, want 1 idle",
			stats.OpenConnections, stats.InUse)
	}

	// That connection goes back to the pool, so it must not keep the short
	// lock_timeout: the service's own queries would inherit it.
	leaked, err := waiterDB.Conn(ctx)
	if err != nil {
		t.Fatalf("check pooled connection: %v", err)
	}
	defer func() { _ = leaked.Close() }()
	var lockTimeout string
	if err := leaked.QueryRowContext(ctx, "SHOW lock_timeout").Scan(&lockTimeout); err != nil {
		t.Fatalf("read lock_timeout: %v", err)
	}
	if lockTimeout != "0" {
		t.Errorf("pooled connection still has lock_timeout = %q, want the default 0", lockTimeout)
	}
}

// TestConcurrentMigrations is the two-replicas case: every caller succeeds and
// every version is recorded once.
func TestConcurrentMigrations(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))

	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = migrate.Up(ctx, db, "dispatch", migrations.Dispatch(), migrate.Options{
				LockID: migrate.LockIDSharedPostgres,
				Logger: testLogger(t),
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("caller %d failed: %v", i, err)
		}
	}

	rows, err := db.QueryContext(ctx,
		`SELECT version_id, count(*) FROM schema_migrations_dispatch WHERE is_applied GROUP BY version_id ORDER BY version_id`)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var version, count int64
		if err := rows.Scan(&version, &count); err != nil {
			t.Fatalf("scan ledger: %v", err)
		}
		got = append(got, fmt.Sprintf("%d x%d", version, count))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if want := "0 x1,1 x1,2 x1"; strings.Join(got, ",") != want {
		t.Errorf("ledger = %v, want %s", got, want)
	}
}

// TestLeastPrivilege runs the migrations as the service's role would: a
// non-superuser that owns the database and nothing else.
func TestLeastPrivilege(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	role := scratchName(t) + "_app"
	adminDSN := newScratchDatabase(t, base, role)

	appDSN, err := dsnFor(adminDSN, databaseName(t, adminDSN), role, "test")
	if err != nil {
		t.Fatalf("build app dsn: %v", err)
	}
	app := openDB(t, appDSN)
	var isSuper, ownsDB bool
	if err := app.QueryRowContext(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&isSuper); err != nil {
		t.Fatalf("read role: %v", err)
	}
	if isSuper {
		t.Fatalf("test role %s is a superuser; the point of this test is that it is not", role)
	}
	if err := app.QueryRowContext(ctx,
		`SELECT pg_get_userbyid(datdba) = current_user FROM pg_database WHERE datname = current_database()`).Scan(&ownsDB); err != nil {
		t.Fatalf("read database owner: %v", err)
	}
	if !ownsDB {
		t.Fatalf("test role %s does not own the database", role)
	}

	mustMigrate(ctx, t, app, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	mustMigrate(ctx, t, app, "notification", migrations.Notification(), migrate.LockIDSharedPostgres)

	for _, table := range []string{"schema_migrations_dispatch", "schema_migrations_notification", "dispatch_jobs", "campaigns"} {
		if owner := tableOwner(ctx, t, app, table); owner != role {
			t.Errorf("%s is owned by %q, want %q", table, owner, role)
		}
	}
}

// databaseName reads the database the DSN points at.
func databaseName(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	return strings.TrimPrefix(u.Path, "/")
}

func tableOwner(ctx context.Context, t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var owner string
	if err := db.QueryRowContext(ctx,
		`SELECT tableowner FROM pg_tables WHERE schemaname = 'public' AND tablename = $1`, table).Scan(&owner); err != nil {
		t.Fatalf("read owner of %s: %v", table, err)
	}
	return owner
}

// TestTimescale covers the tracking database: the admin-installed extension,
// the hypertable and its policies, and the clear error when the extension is
// missing.
func TestTimescale(t *testing.T) {
	base := envDSN(t, timescaleDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	// The admin owns the extension; the service's role only owns its tables.
	role := scratchName(t) + "_app"
	adminDSN := newScratchDatabase(t, base, role)
	admin := openDB(t, adminDSN)
	mustExec(ctx, t, admin, `CREATE EXTENSION IF NOT EXISTS timescaledb`)

	appDSN, err := dsnFor(adminDSN, databaseName(t, adminDSN), role, "test")
	if err != nil {
		t.Fatalf("build app dsn: %v", err)
	}
	app := openDB(t, appDSN)
	mustMigrate(ctx, t, app, "tracking", migrations.Tracking(), migrate.LockIDTimescale)

	var hypertables int
	var compressionEnabled bool
	var tableOwnerName string
	if err := app.QueryRowContext(ctx, `
SELECT count(*), COALESCE(bool_and(compression_enabled), FALSE), COALESCE(max(owner::text), '')
FROM timescaledb_information.hypertables
WHERE hypertable_name = 'telemetry_samples'`).Scan(&hypertables, &compressionEnabled, &tableOwnerName); err != nil {
		t.Fatalf("read hypertables: %v", err)
	}
	if hypertables != 1 {
		t.Fatalf("telemetry_samples is not a hypertable")
	}
	if !compressionEnabled {
		t.Errorf("compression is not enabled on telemetry_samples")
	}
	if tableOwnerName != role {
		t.Errorf("hypertable owner = %q, want %q", tableOwnerName, role)
	}

	// The chunk interval comes from create_hypertable's chunk_time_interval;
	// seconds compare the same whatever interval the view renders.
	var chunkIntervalSeconds float64
	if err := app.QueryRowContext(ctx, `
SELECT extract(epoch FROM time_interval)
FROM timescaledb_information.dimensions
WHERE hypertable_name = 'telemetry_samples'
  AND dimension_type = 'Time'`).Scan(&chunkIntervalSeconds); err != nil {
		t.Fatalf("read chunk interval: %v", err)
	}
	if chunkIntervalSeconds != 24*60*60 {
		t.Errorf("chunk interval = %v seconds, want one day (86400)", chunkIntervalSeconds)
	}

	var segmentBy, orderBy string
	if err := app.QueryRowContext(ctx, `
SELECT COALESCE(string_agg(attname, ',' ORDER BY segmentby_column_index)
                    FILTER (WHERE segmentby_column_index IS NOT NULL), ''),
       COALESCE(string_agg(attname || CASE WHEN orderby_asc THEN ' ASC' ELSE ' DESC' END,
                          ',' ORDER BY orderby_column_index)
                    FILTER (WHERE orderby_column_index IS NOT NULL), '')
FROM timescaledb_information.compression_settings
WHERE hypertable_name = 'telemetry_samples'`).Scan(&segmentBy, &orderBy); err != nil {
		t.Fatalf("read compression settings: %v", err)
	}
	if segmentBy != "tenant_id,device_id" {
		t.Errorf("compress_segmentby = %q, want tenant_id,device_id", segmentBy)
	}
	if orderBy != "observed_at DESC" {
		t.Errorf("compress_orderby = %q, want observed_at DESC", orderBy)
	}

	jobs := map[string]string{}
	rows, err := app.QueryContext(ctx, `
SELECT proc_name, COALESCE(config->>'drop_after', config->>'compress_after', '')
FROM timescaledb_information.jobs
WHERE hypertable_name = 'telemetry_samples'
  AND proc_name IN ('policy_retention', 'policy_compression')`)
	if err != nil {
		t.Fatalf("read policies: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			t.Fatalf("scan policy: %v", err)
		}
		jobs[name] = value
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read policies: %v", err)
	}
	if got := jobs["policy_retention"]; got != "90 days" {
		t.Errorf("retention policy drops after %q, want 90 days", got)
	}
	if got := jobs["policy_compression"]; got != "7 days" {
		t.Errorf("compression policy compresses after %q, want 7 days", got)
	}

	// Same schema check as TestEquivalence, for the tracking tables.
	ensureDSN := newScratchDatabase(t, base, "")
	ensureDB := openDB(t, ensureDSN)
	mustExec(ctx, t, ensureDB, `CREATE EXTENSION IF NOT EXISTS timescaledb`)
	ensureTrackingSchema(ctx, t, ensureDB)
	ensureSnapshot := snapshotCatalog(ctx, t, ensureDB)
	migratedSnapshot := snapshotCatalog(ctx, t, app)
	requireTables(t, ensureSnapshot, "telemetry_samples", "tracking_quarantine")
	requireTables(t, migratedSnapshot, "telemetry_samples", "tracking_quarantine")
	compareCatalogs(t, ensureSnapshot, migratedSnapshot)

	// Without the extension the migrations must stop with the admin command,
	// not with a pile of "function does not exist" errors.
	noExtDB := openDB(t, newScratchDatabaseFromTemplate(t, base, "", "template0"))
	noExtErr := migrate.Up(ctx, noExtDB, "tracking", migrations.Tracking(), migrate.Options{
		LockID: migrate.LockIDTimescale,
		Logger: testLogger(t),
	})
	if noExtErr == nil {
		t.Fatal("tracking migrations succeeded without the timescaledb extension")
	}
	if !strings.Contains(noExtErr.Error(), "CREATE EXTENSION IF NOT EXISTS timescaledb;") {
		t.Errorf("missing-extension error does not name the admin command: %v", noExtErr)
	}
	if !strings.Contains(noExtErr.Error(), "timescaledb") {
		t.Errorf("missing-extension error does not mention timescaledb: %v", noExtErr)
	}
}

// TestTimescaleCompressedHypertable is the live-database case: compression is
// already on with an operator's own settings, and a chunk is already
// compressed. The baseline must not try to change compression settings, which
// TimescaleDB refuses once chunks are compressed, and must not lose the
// compressed chunk.
func TestTimescaleCompressedHypertable(t *testing.T) {
	base := envDSN(t, timescaleDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))
	mustExec(ctx, t, db, `CREATE EXTENSION IF NOT EXISTS timescaledb`)

	// The schema a running deployment already has: hypertable, compression and
	// policies, created by the Go safety net.
	ensureTrackingSchema(ctx, t, db)
	mustExec(ctx, t, db, `
ALTER TABLE telemetry_samples SET (
  timescaledb.compress_segmentby = 'device_id',
  timescaledb.compress_orderby = 'observed_at ASC'
)`)
	mustExec(ctx, t, db, `
INSERT INTO telemetry_samples (tenant_id, device_id, observed_at, latitude, longitude)
SELECT 'tenant-a', 'device-1', now() - INTERVAL '30 days' + (n || ' minutes')::interval, 6.5, 3.4
FROM generate_series(1, 5) AS n`)
	mustExec(ctx, t, db, `SELECT compress_chunk(c) FROM show_chunks('telemetry_samples') c`)

	var compressedBefore int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM timescaledb_information.chunks
WHERE hypertable_name = 'telemetry_samples' AND is_compressed`).Scan(&compressedBefore); err != nil {
		t.Fatalf("count compressed chunks: %v", err)
	}
	if compressedBefore == 0 {
		t.Fatal("no chunk was compressed; the test would not exercise a live compressed hypertable")
	}

	mustMigrate(ctx, t, db, "tracking", migrations.Tracking(), migrate.LockIDTimescale)

	if got := ledgerVersions(ctx, t, db, "schema_migrations_tracking"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2, 3, 4, 5, 6}) {
		t.Errorf("tracking ledger = %v, want [0 1 2 3 4 5 6]", got)
	}

	var compressionEnabled bool
	if err := db.QueryRowContext(ctx, `
SELECT compression_enabled FROM timescaledb_information.hypertables
WHERE hypertable_name = 'telemetry_samples'`).Scan(&compressionEnabled); err != nil {
		t.Fatalf("read compression_enabled: %v", err)
	}
	if !compressionEnabled {
		t.Error("compression was turned off by the migration")
	}

	var segmentBy, orderBy string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(string_agg(attname, ',' ORDER BY segmentby_column_index)
                    FILTER (WHERE segmentby_column_index IS NOT NULL), ''),
       COALESCE(string_agg(attname || CASE WHEN orderby_asc THEN ' ASC' ELSE ' DESC' END,
                          ',' ORDER BY orderby_column_index)
                    FILTER (WHERE orderby_column_index IS NOT NULL), '')
FROM timescaledb_information.compression_settings
WHERE hypertable_name = 'telemetry_samples'`).Scan(&segmentBy, &orderBy); err != nil {
		t.Fatalf("read compression settings: %v", err)
	}
	if segmentBy != "device_id" {
		t.Errorf("compress_segmentby = %q, want the operator's device_id left alone", segmentBy)
	}
	if orderBy != "observed_at ASC" {
		t.Errorf("compress_orderby = %q, want the operator's observed_at ASC left alone", orderBy)
	}

	var compressedAfter int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM timescaledb_information.chunks
WHERE hypertable_name = 'telemetry_samples' AND is_compressed`).Scan(&compressedAfter); err != nil {
		t.Fatalf("count compressed chunks after migrating: %v", err)
	}
	if compressedAfter != compressedBefore {
		t.Errorf("compressed chunks changed from %d to %d", compressedBefore, compressedAfter)
	}
}

// TestOwnershipPreflight is the admin-owned table case. Ownership is checked
// before the first migration, so nothing is written and the error names the
// table and the fix. Once the table is reassigned, the same run succeeds.
func TestOwnershipPreflight(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	role := scratchName(t) + "_app"
	dsn := newScratchDatabase(t, base, role)
	admin := openDB(t, dsn)
	// The current shape, created by the other (admin) role, so the migration
	// only has to alter it after ownership is fixed.
	mustExec(ctx, t, admin, `
CREATE TABLE dispatch_jobs (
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
)`)

	appDSN, err := dsnFor(dsn, databaseName(t, dsn), role, "test")
	if err != nil {
		t.Fatalf("build app dsn: %v", err)
	}
	app := openDB(t, appDSN)

	err = migrate.Up(ctx, app, "dispatch", migrations.Dispatch(), migrate.Options{
		LockID: migrate.LockIDSharedPostgres,
		Logger: testLogger(t),
	})
	if err == nil {
		t.Fatal("migrations ran while dispatch_jobs was owned by another role")
	}
	for _, want := range []string{"dispatch_jobs", "OWNER TO", role} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("preflight error does not contain %q: %v", want, err)
		}
	}

	// It failed before the first migration, not part-way through one.
	var ledgerExists bool
	if err := app.QueryRowContext(ctx,
		`SELECT to_regclass('public.schema_migrations_dispatch') IS NOT NULL`).Scan(&ledgerExists); err != nil {
		t.Fatalf("check ledger table: %v", err)
	}
	if ledgerExists {
		t.Error("preflight failure still created the migration ledger")
	}

	// The fix the error describes makes the same run pass.
	mustExec(ctx, t, admin, fmt.Sprintf("ALTER TABLE dispatch_jobs OWNER TO %s", quoteIdent(role)))
	mustMigrate(ctx, t, app, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)
	if owner := tableOwner(ctx, t, app, "dispatch_jobs"); owner != role {
		t.Errorf("dispatch_jobs owner = %q, want %q", owner, role)
	}
}

// TestDeliveredAtBadTimestamps pins the safe cast: impossible dates and junk do
// not fail the migration, and the row is left exactly as it was, like
// collectDeliveredBackfill skipping an entry it cannot decode.
func TestDeliveredAtBadTimestamps(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))
	ensureDispatchSchema(ctx, t, db)

	seed := func(id, occurredAt string) {
		t.Helper()
		payload := fmt.Sprintf(
			`{"id":%q,"priority":"high","timeline":[{"id":"e1","type":"job_status_updated","summary":"delivered","occurred_at":%q,"metadata":{"to_status":"delivered"}}]}`,
			id, occurredAt)
		mustExec(ctx, t, db, `
INSERT INTO dispatch_jobs (tenant_id, id, reference, status, priority, pickup_address, dropoff_address,
    cargo_type, cargo_description, assigned_driver_id, assigned_driver_phone, assigned_vehicle_id, created_by,
    deadline, delivered_at, created_at, updated_at, payload, late_alerted)
VALUES ('tenant-a', $1, 'REF-' || $1, 'delivered', 'high', 'Ikeja', 'Lekki', '', '', '', '', '', '', NULL, NULL,
        '2025-12-01T00:00:00Z', '2025-12-02T00:00:00Z', $2::jsonb, FALSE)`, id, payload)
	}

	bad := map[string]string{
		"job-impossible":  "2026-13-45T25:61:61Z",
		"job-short-month": "2026-02-30T10:00:00Z",
		"job-garbage":     "not-a-date",
	}
	for id, occurredAt := range bad {
		seed(id, occurredAt)
	}
	seed("job-valid", "2026-01-02T03:04:05Z")

	payloadsBefore := map[string]string{}
	for id := range bad {
		var payload string
		if err := db.QueryRowContext(ctx, `SELECT payload::text FROM dispatch_jobs WHERE tenant_id = 'tenant-a' AND id = $1`, id).Scan(&payload); err != nil {
			t.Fatalf("read %s before: %v", id, err)
		}
		payloadsBefore[id] = payload
	}

	mustMigrate(ctx, t, db, "dispatch", migrations.Dispatch(), migrate.LockIDSharedPostgres)

	for id := range bad {
		var deliveredAt sql.NullTime
		var payload string
		if err := db.QueryRowContext(ctx,
			`SELECT delivered_at, payload::text FROM dispatch_jobs WHERE tenant_id = 'tenant-a' AND id = $1`, id).
			Scan(&deliveredAt, &payload); err != nil {
			t.Fatalf("read %s after: %v", id, err)
		}
		if deliveredAt.Valid {
			t.Errorf("%s was stamped with %v despite an unusable occurred_at", id, deliveredAt.Time)
		}
		if payload != payloadsBefore[id] {
			t.Errorf("%s payload changed:\n before: %s\n after:  %s", id, payloadsBefore[id], payload)
		}
	}

	var deliveredAt, payloadDeliveredAt string
	if err := db.QueryRowContext(ctx, `
SELECT to_char(delivered_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
       COALESCE(payload->>'delivered_at', '')
FROM dispatch_jobs WHERE tenant_id = 'tenant-a' AND id = 'job-valid'`).Scan(&deliveredAt, &payloadDeliveredAt); err != nil {
		t.Fatalf("read valid row: %v", err)
	}
	if deliveredAt != "2026-01-02T03:04:05Z" {
		t.Errorf("valid row delivered_at = %q, want 2026-01-02T03:04:05Z", deliveredAt)
	}
	if payloadDeliveredAt != "2026-01-02T03:04:05Z" {
		t.Errorf("valid row payload.delivered_at = %q, want 2026-01-02T03:04:05Z", payloadDeliveredAt)
	}

	if got := ledgerVersions(ctx, t, db, "schema_migrations_dispatch"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2}) {
		t.Errorf("dispatch ledger = %v, want [0 1 2]", got)
	}
}

// TestConcurrentStartupCallback is the full startup sequence (migrations then
// EnsureSchema in a callback): concurrent replicas all succeed, and the
// callbacks never overlap because they run under the same lock.
func TestConcurrentStartupCallback(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))

	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	var active, peak int32
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = migrate.UpWithCallback(ctx, db, "dispatch", migrations.Dispatch(), migrate.Options{
				LockID: migrate.LockIDSharedPostgres,
				Logger: testLogger(t),
			}, func(context.Context) error {
				current := atomic.AddInt32(&active, 1)
				for {
					observed := atomic.LoadInt32(&peak)
					if current <= observed || atomic.CompareAndSwapInt32(&peak, observed, current) {
						break
					}
				}
				time.Sleep(50 * time.Millisecond)
				atomic.AddInt32(&active, -1)
				if current > 1 {
					return fmt.Errorf("%d startup callbacks ran at once", current)
				}
				return nil
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("caller %d failed: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&peak); got != 1 {
		t.Errorf("%d callbacks ran at once; the startup steps must be serialised", got)
	}
	if got := ledgerVersions(ctx, t, db, "schema_migrations_dispatch"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2}) {
		t.Errorf("dispatch ledger = %v, want each version once", got)
	}
}

// TestLockWaitSucceedsAfterRelease covers the other side of the wait: the
// holder releases before the timeout, so the replica proceeds instead of
// failing.
func TestLockWaitSucceedsAfterRelease(t *testing.T) {
	base := envDSN(t, pgDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	dsn := newScratchDatabase(t, base, "")
	holderDB := openDB(t, dsn)
	waiterDB := openDB(t, dsn)

	holder, err := holderDB.Conn(ctx)
	if err != nil {
		t.Fatalf("pin holder connection: %v", err)
	}
	defer func() { _ = holder.Close() }()
	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", migrate.LockIDSharedPostgres); err != nil {
		t.Fatalf("hold advisory lock: %v", err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(300 * time.Millisecond)
		if _, err := holder.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", migrate.LockIDSharedPostgres); err != nil {
			t.Logf("release advisory lock: %v", err)
		}
	}()

	err = migrate.Up(ctx, waiterDB, "dispatch", migrations.Dispatch(), migrate.Options{
		LockID:      migrate.LockIDSharedPostgres,
		LockTimeout: 10 * time.Second,
		Logger:      testLogger(t),
	})
	<-released
	if err != nil {
		t.Fatalf("migrations failed although the lock holder released before the timeout: %v", err)
	}
	if got := ledgerVersions(ctx, t, waiterDB, "schema_migrations_dispatch"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2}) {
		t.Errorf("dispatch ledger = %v, want [0 1 2]", got)
	}
}
