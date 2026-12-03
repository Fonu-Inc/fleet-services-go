// Package migrate applies a service's embedded SQL migrations at startup.
//
// Each service owns its own schema and runs as its own limited Postgres role,
// so the migrations are applied by the service itself rather than by a
// deployment job: the role that owns the tables is the only one allowed to
// change them.
//
// A run takes a session-level advisory lock, so the two replicas that start at
// the same time apply a migration once and the loser waits. goose records what
// it applied in a per-service version table, which is what makes a second run
// (or a restart) a no-op.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

const (
	// LockIDSharedPostgres guards migrations in the Postgres database shared by
	// dispatch and notification. Both services run against the same instance,
	// so they must use the same key and serialise against each other.
	//
	// The TypeScript services hold 8246113070001 for their own migrations.
	// These values sit next to it but are deliberately different, so the two
	// codebases can never take each other's lock and skip work.
	LockIDSharedPostgres int64 = 8246113070002
	// LockIDTimescale guards migrations in the tracking service's TimescaleDB
	// database, which is a separate instance.
	LockIDTimescale int64 = 8246113070003

	// DefaultLockTimeout bounds how long a replica waits for another replica's
	// migration run before giving up. Acquisition is a blocking advisory lock
	// with lock_timeout set, so a stuck run turns into an error instead of a
	// startup that hangs forever.
	DefaultLockTimeout = 60 * time.Second
)

// Options tunes a run. The zero value is usable: the caller must set LockID,
// because picking one implicitly could silently share a lock with another
// codebase's migrations.
type Options struct {
	// LockID is the advisory lock key; use LockIDSharedPostgres or
	// LockIDTimescale.
	LockID int64
	// LockTimeout bounds the wait for another replica's run. Defaults to
	// DefaultLockTimeout.
	LockTimeout time.Duration
	// Logger receives one event per applied migration. Defaults to
	// slog.Default().
	Logger *slog.Logger
}

// Up applies every pending migration in fsys. It returns nil when the schema is
// already up to date, and an error if a migration failed; a failed migration is
// rolled back by goose, so the version table only records complete migrations.
func Up(ctx context.Context, db *sql.DB, service string, fsys fs.FS, opts Options) error {
	if db == nil {
		return errors.New("migrate: nil database")
	}
	if opts.LockID == 0 {
		return fmt.Errorf("migrate: %s: no advisory lock id configured", service)
	}
	// goose pins one connection for the advisory lock and needs another to
	// execute the migration, so a pool of one would deadlock the startup
	// rather than run it. 0 means unlimited and is fine.
	if max := db.Stats().MaxOpenConnections; max > 0 && max < 2 {
		return fmt.Errorf("migrate: %s: pool allows %d connection, migrations need at least 2 (raise DB_MAX_OPEN_CONNS)", service, max)
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	tableName := "schema_migrations_" + service
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}

	store, err := database.NewStore(database.DialectPostgres, tableName)
	if err != nil {
		return fmt.Errorf("migrate: %s: version table %q: %w", service, tableName, err)
	}
	// The dialect stays empty: it is only used to build goose's default store,
	// and this runner supplies its own (per-service table name).
	provider, err := goose.NewProvider(
		"",
		db,
		fsys,
		goose.WithStore(store),
		goose.WithSessionLocker(&sessionLocker{lockID: opts.LockID, timeout: lockTimeout}),
	)
	if err != nil {
		return fmt.Errorf("migrate: %s: load migrations: %w", service, err)
	}

	log.Info("migrations_start",
		"table", tableName,
		"lock_id", opts.LockID,
		"lock_timeout_ms", lockTimeout.Milliseconds(),
	)

	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %s: apply migrations: %w", service, err)
	}

	for _, result := range results {
		if result.Source == nil {
			continue
		}
		// Duration and version are what an operator needs to line a slow
		// startup up with the migration responsible for it.
		log.Info("migration_applied",
			"version", result.Source.Version,
			"name", result.Source.Path,
			"duration_ms", result.Duration.Milliseconds(),
		)
	}

	if len(results) == 0 {
		log.Info("migrations_none_pending", "table", tableName)
		return nil
	}

	log.Info("migrations_complete", "applied", len(results), "table", tableName)
	return nil
}

// sessionLocker is goose's session locker with a lock id we control.
//
// goose's own locker polls pg_try_advisory_lock on a retry budget. Blocking on
// pg_advisory_lock with lock_timeout gives the same guarantee in one place: a
// second replica waits for the first, and if the first never finishes the
// waiter fails with a clear timeout instead of hanging.
type sessionLocker struct {
	lockID  int64
	timeout time.Duration
}

func (l *sessionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	// SET takes no bind parameters, and the value is a duration we computed.
	// Milliseconds is the unit PostgreSQL uses when none is given; a zero value
	// would disable the timeout, which is the behaviour this exists to avoid.
	timeoutMS := l.timeout.Milliseconds()
	if timeoutMS < 1 {
		timeoutMS = 1
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET lock_timeout = %d", timeoutMS)); err != nil {
		return fmt.Errorf("set lock_timeout: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", l.lockID); err != nil {
		// goose only closes the connection when this fails, and closing hands
		// it back to the pool, so undo the session setting here. WithoutCancel
		// keeps the reset running when the failure was the context ending.
		if _, resetErr := conn.ExecContext(context.WithoutCancel(ctx), "SET lock_timeout = DEFAULT"); resetErr != nil {
			err = fmt.Errorf("%w (reset lock_timeout: %w)", err, resetErr)
		}
		return fmt.Errorf("acquire advisory lock %d: %w", l.lockID, err)
	}
	return nil
}

func (l *sessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	_, unlockErr := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", l.lockID)
	// goose closes the connection after this, which returns it to the pool, so
	// leave it as the rest of the service expects and as the failed-acquisition
	// path does: lock_timeout must not leak into its queries.
	if _, err := conn.ExecContext(ctx, "SET lock_timeout = DEFAULT"); err != nil && unlockErr == nil {
		unlockErr = fmt.Errorf("reset lock_timeout: %w", err)
	}
	if unlockErr != nil {
		return fmt.Errorf("release advisory lock %d: %w", l.lockID, unlockErr)
	}
	return nil
}

// The provider takes any lock.SessionLocker, so keep the contract checked here.
var _ lock.SessionLocker = (*sessionLocker)(nil)
