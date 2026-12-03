package migrate_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/truckmoov/services-go/pkg/db/migrate"
)

// The runner pins one connection for the advisory lock and needs another to run
// the SQL, so a pool of one would deadlock startup. It has to say so instead.
func TestUpRejectsPoolWithOneConnection(t *testing.T) {
	// sql.Open does not connect and the check reads the configured limit, so
	// this test needs no database.
	db, err := sql.Open("pgx", "postgres://user:pass@127.0.0.1:1/never?sslmode=disable")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	migrations := fstest.MapFS{
		"00001_baseline.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nSELECT 1;\n")},
	}
	err = migrate.Up(context.Background(), db, "dispatch", migrations, migrate.Options{LockID: 1})
	if err == nil {
		t.Fatal("migrations ran with a single-connection pool")
	}
	if !strings.Contains(err.Error(), "at least 2") {
		t.Fatalf("error does not explain the minimum pool size: %v", err)
	}
}
