// Package migrate applies a service's embedded SQL migrations at startup,
// under a Postgres advisory lock so concurrent replicas apply each one once.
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
)

const (
	// The TypeScript services hold 8246113070001; these must never collide with it.
	LockIDSharedPostgres int64 = 8246113070002
	LockIDTimescale      int64 = 8246113070003

	DefaultLockTimeout = 5 * time.Minute
)

// Options has no default LockID: guessing one could share a lock with another codebase.
type Options struct {
	LockID      int64
	LockTimeout time.Duration
	Logger      *slog.Logger
}

func Up(ctx context.Context, db *sql.DB, service string, fsys fs.FS, opts Options) error {
	return UpWithCallback(ctx, db, service, fsys, opts, nil)
}

// UpWithCallback runs afterMigrations while the advisory lock is still held,
// so a caller's EnsureSchema cannot race another replica's migration run.
func UpWithCallback(ctx context.Context, db *sql.DB, service string, fsys fs.FS, opts Options, afterMigrations func(context.Context) error) error {
	if db == nil {
		return errors.New("migrate: nil database")
	}
	if opts.LockID == 0 {
		return fmt.Errorf("migrate: %s: no advisory lock id configured", service)
	}
	// One pinned connection holds the lock and goose needs another to migrate.
	if max := db.Stats().MaxOpenConnections; max > 0 && max < 2 {
		return fmt.Errorf("migrate: %s: pool allows %d connection, migrations need at least 2 (raise DB_MAX_OPEN_CONNS)", service, max)
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}
	tableName := "schema_migrations_" + service

	tables, err := touchedTables(fsys)
	if err != nil {
		return fmt.Errorf("migrate: %s: read migration files: %w", service, err)
	}
	store, err := database.NewStore(database.DialectPostgres, tableName)
	if err != nil {
		return fmt.Errorf("migrate: %s: version table %q: %w", service, tableName, err)
	}
	provider, err := goose.NewProvider("", db, fsys, goose.WithStore(store))
	if err != nil {
		return fmt.Errorf("migrate: %s: load migrations: %w", service, err)
	}

	log.Info("migrations_start", "table", tableName, "lock_id", opts.LockID, "lock_timeout_ms", lockTimeout.Milliseconds())

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %s: reserve a connection for the advisory lock: %w", service, err)
	}
	defer func() { _ = conn.Close() }()

	lock := &advisoryLock{id: opts.LockID, timeout: lockTimeout, log: log}
	if err := lock.acquire(ctx, conn); err != nil {
		return fmt.Errorf("migrate: %s: %w", service, err)
	}
	released := false
	defer func() {
		if released {
			return
		}
		if err := lock.release(context.WithoutCancel(ctx), conn); err != nil {
			log.Error("migration_lock_release_failed", "lock_id", opts.LockID, "error", err.Error())
		}
	}()

	if err := checkTableOwnership(ctx, db, service, tables, log); err != nil {
		return err
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %s: apply migrations: %w", service, err)
	}
	for _, result := range results {
		if result.Source != nil {
			log.Info("migration_applied", "version", result.Source.Version, "name", result.Source.Path, "duration_ms", result.Duration.Milliseconds())
		}
	}
	if afterMigrations != nil {
		if err := afterMigrations(ctx); err != nil {
			return fmt.Errorf("migrate: %s: startup steps after migrations: %w", service, err)
		}
	}

	if err := lock.release(context.WithoutCancel(ctx), conn); err != nil {
		return fmt.Errorf("migrate: %s: %w", service, err)
	}
	released = true
	if len(results) == 0 {
		log.Info("migrations_none_pending", "table", tableName)
		return nil
	}
	log.Info("migrations_complete", "applied", len(results), "table", tableName)
	return nil
}
