package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// lockRetryWindow splits the wait so a replica queued behind another logs while it waits.
const lockRetryWindow = 3 * time.Second

// advisoryLock blocks on pg_advisory_lock under lock_timeout, so a stuck run
// becomes a clear error instead of a startup that hangs.
type advisoryLock struct {
	id      int64
	timeout time.Duration
	log     *slog.Logger
}

func (l *advisoryLock) acquire(ctx context.Context, conn *sql.Conn) error {
	start := time.Now()
	deadline := start.Add(l.timeout)
	var lastErr error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			timedOut := fmt.Errorf("acquire advisory lock %d: timed out after %s waiting for another migration run", l.id, l.timeout)
			if err := resetLockTimeout(context.WithoutCancel(ctx), conn); err != nil {
				return fmt.Errorf("%w (reset lock_timeout: %w)", timedOut, err)
			}
			if lastErr != nil {
				return fmt.Errorf("%w: %w", timedOut, lastErr)
			}
			return timedOut
		}
		// A lock_timeout of 0 would disable the timeout altogether.
		windowMS := max(min(remaining, lockRetryWindow).Milliseconds(), 1)
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET lock_timeout = %d", windowMS)); err != nil {
			return fmt.Errorf("set lock_timeout: %w", err)
		}
		_, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", l.id)
		if err == nil {
			return nil
		}
		if !isLockTimeout(err) {
			if resetErr := resetLockTimeout(context.WithoutCancel(ctx), conn); resetErr != nil {
				err = fmt.Errorf("%w (reset lock_timeout: %w)", err, resetErr)
			}
			return fmt.Errorf("acquire advisory lock %d: %w", l.id, err)
		}
		lastErr = err
		l.log.Info("waiting_for_migration_lock", "lock_id", l.id, "waited_ms", time.Since(start).Milliseconds())
	}
}

func (l *advisoryLock) release(ctx context.Context, conn *sql.Conn) error {
	_, unlockErr := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", l.id)
	if err := resetLockTimeout(ctx, conn); err != nil && unlockErr == nil {
		unlockErr = fmt.Errorf("reset lock_timeout: %w", err)
	}
	if unlockErr != nil {
		return fmt.Errorf("release advisory lock %d: %w", l.id, unlockErr)
	}
	return nil
}

// The connection returns to the pool, so lock_timeout must not leak into the service's queries.
func resetLockTimeout(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, "SET lock_timeout = DEFAULT")
	return err
}

// isLockTimeout matches SQLSTATE 55P03, lock_not_available.
func isLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}
