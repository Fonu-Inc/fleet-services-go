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
// (or a restart) a no-op. The repository EnsureSchema calls run through the
// same lock, so their DDL cannot race either.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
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
	DefaultLockTimeout = 5 * time.Minute

	// lockRetryWindow splits a long wait into attempts. lock_timeout covers one
	// attempt at a time, which lets a replica that is queued behind another run
	// log that it is waiting instead of blocking silently until it gives up.
	lockRetryWindow = 3 * time.Second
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
	return UpWithCallback(ctx, db, service, fsys, opts, nil)
}

// UpWithCallback applies every pending migration in fsys and then calls
// afterMigrations while the advisory lock is still held, so a caller's
// EnsureSchema safety net cannot race another replica's migration run.
// afterMigrations uses the pool as usual; the lock is only a mutex, and the
// pinned connection holding it is not passed to the callback.
//
// The lock is always released, including when a migration, the callback, or the
// context fails or is cancelled.
func UpWithCallback(ctx context.Context, db *sql.DB, service string, fsys fs.FS, opts Options, afterMigrations func(context.Context) error) error {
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

	// The preflight needs to know which tables the migrations touch before it
	// can check that this role may change them. Read the same embedded files
	// goose reads, so a new migration is covered without another list to keep
	// in step.
	tables, err := touchedTables(fsys)
	if err != nil {
		return fmt.Errorf("migrate: %s: read migration files: %w", service, err)
	}

	store, err := database.NewStore(database.DialectPostgres, tableName)
	if err != nil {
		return fmt.Errorf("migrate: %s: version table %q: %w", service, tableName, err)
	}
	// The dialect stays empty: it is only used to build goose's default store,
	// and this runner supplies its own (per-service table name).
	//
	// No session locker is passed: this runner holds the lock itself so the
	// callback can run before it is released.
	provider, err := goose.NewProvider(
		"",
		db,
		fsys,
		goose.WithStore(store),
	)
	if err != nil {
		return fmt.Errorf("migrate: %s: load migrations: %w", service, err)
	}

	log.Info("migrations_start",
		"table", tableName,
		"lock_id", opts.LockID,
		"lock_timeout_ms", lockTimeout.Milliseconds(),
	)

	// The advisory lock lives on one pinned connection for the whole run. The
	// migrations and the callback use the rest of the pool.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %s: reserve a connection for the advisory lock: %w", service, err)
	}
	defer func() { _ = conn.Close() }()

	locker := &sessionLocker{lockID: opts.LockID, timeout: lockTimeout, log: log}
	if lockErr := locker.SessionLock(ctx, conn); lockErr != nil {
		return fmt.Errorf("migrate: %s: %w", service, lockErr)
	}

	// Named so a failure to release the lock is reported together with whatever
	// ended the run. WithoutCancel keeps the unlock running after a cancelled
	// startup, so the session never returns to the pool still holding it.
	unlocked := false
	defer func() {
		if unlocked {
			return
		}
		if unlockErr := locker.SessionUnlock(context.WithoutCancel(ctx), conn); unlockErr != nil {
			log.Error("migration_lock_release_failed", "lock_id", opts.LockID, "error", unlockErr.Error())
		}
	}()

	if ownErr := checkTableOwnership(ctx, db, service, tables, log); ownErr != nil {
		return ownErr
	}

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

	if afterMigrations != nil {
		if cbErr := afterMigrations(ctx); cbErr != nil {
			return fmt.Errorf("migrate: %s: startup steps after migrations: %w", service, cbErr)
		}
	}

	if err := locker.SessionUnlock(context.WithoutCancel(ctx), conn); err != nil {
		return fmt.Errorf("migrate: %s: %w", service, err)
	}
	unlocked = true

	if len(results) == 0 {
		log.Info("migrations_none_pending", "table", tableName)
		return nil
	}

	log.Info("migrations_complete", "applied", len(results), "table", tableName)
	return nil
}

// sessionLocker holds a Postgres advisory lock on one connection.
//
// goose's own locker polls pg_try_advisory_lock on a retry budget. Blocking on
// pg_advisory_lock with lock_timeout gives the same guarantee in one place: a
// second replica waits for the first, and if the first never finishes the
// waiter fails with a clear timeout instead of hanging. The wait is split into
// windows so a long wait is visible in the logs while it happens.
type sessionLocker struct {
	lockID  int64
	timeout time.Duration
	log     *slog.Logger
}

func (l *sessionLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	timeout := l.timeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	start := time.Now()
	deadline := start.Add(timeout)
	var lastErr error

	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if _, resetErr := conn.ExecContext(context.WithoutCancel(ctx), "SET lock_timeout = DEFAULT"); resetErr != nil {
				return fmt.Errorf("acquire advisory lock %d: timed out after %s waiting for another migration run (reset lock_timeout: %w)", l.lockID, timeout, resetErr)
			}
			if lastErr != nil {
				return fmt.Errorf("acquire advisory lock %d: timed out after %s waiting for another migration run: %w", l.lockID, timeout, lastErr)
			}
			return fmt.Errorf("acquire advisory lock %d: timed out after %s waiting for another migration run", l.lockID, timeout)
		}
		window := remaining
		if window > lockRetryWindow {
			window = lockRetryWindow
		}
		// SET takes no bind parameters, and the value is a duration we computed.
		// Milliseconds is the unit PostgreSQL uses when none is given; a zero
		// value would disable the timeout, which is the behaviour this exists to
		// avoid.
		windowMS := window.Milliseconds()
		if windowMS < 1 {
			windowMS = 1
		}
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET lock_timeout = %d", windowMS)); err != nil {
			return fmt.Errorf("set lock_timeout: %w", err)
		}
		if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", l.lockID); err == nil {
			return nil
		} else if !isLockTimeout(err) {
			// The connection goes back to the pool when the run fails, so undo
			// the session setting here.
			if _, resetErr := conn.ExecContext(context.WithoutCancel(ctx), "SET lock_timeout = DEFAULT"); resetErr != nil {
				err = fmt.Errorf("%w (reset lock_timeout: %w)", err, resetErr)
			}
			return fmt.Errorf("acquire advisory lock %d: %w", l.lockID, err)
		} else {
			lastErr = err
		}

		// This window expired: the lock is still held elsewhere. Log it before
		// trying again so a startup stuck behind another migration run says so.
		if l.log != nil {
			l.log.Info("waiting_for_migration_lock",
				"lock_id", l.lockID,
				"waited_ms", time.Since(start).Milliseconds(),
			)
		}
	}
}

func (l *sessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	_, unlockErr := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", l.lockID)
	// The connection goes back to the pool after this, so leave it as the rest
	// of the service expects: lock_timeout must not leak into its queries.
	if _, err := conn.ExecContext(ctx, "SET lock_timeout = DEFAULT"); err != nil && unlockErr == nil {
		unlockErr = fmt.Errorf("reset lock_timeout: %w", err)
	}
	if unlockErr != nil {
		return fmt.Errorf("release advisory lock %d: %w", l.lockID, unlockErr)
	}
	return nil
}

// isLockTimeout reports whether err is PostgreSQL's lock_timeout cancellation
// (SQLSTATE 55P03, lock_not_available).
func isLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}
