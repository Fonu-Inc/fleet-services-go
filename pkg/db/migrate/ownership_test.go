package migrate

import (
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/truckmoov/services-go/pkg/db/migrations"
)

// TestTouchedTables covers the statements the ownership preflight reads: the
// tables named by the migrations are found, and comments, string literals and
// "DO UPDATE SET" do not look like tables.
func TestTouchedTables(t *testing.T) {
	fsys := fstest.MapFS{
		"00001_baseline.sql": &fstest.MapFile{Data: []byte(`-- +goose Up
-- ALTER TABLE commented_out ADD COLUMN IF NOT EXISTS note TEXT;
/* UPDATE also_commented SET note = 'x'; */
CREATE TABLE IF NOT EXISTS alpha (id TEXT PRIMARY KEY);
ALTER TABLE alpha ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_alpha_note ON alpha (note);
UPDATE beta SET note = 'create table not_a_table';
INSERT INTO gamma (id) VALUES ('x') ON CONFLICT (id) DO UPDATE SET id = excluded.id;
DELETE FROM delta WHERE id = 'x';
`)},
	}

	tables, err := touchedTables(fsys)
	if err != nil {
		t.Fatalf("touchedTables: %v", err)
	}
	want := []string{"alpha", "beta", "delta", "gamma"}
	if fmt.Sprint(tables) != fmt.Sprint(want) {
		t.Fatalf("touched tables = %v, want %v", tables, want)
	}
}

// TestTouchedTablesFromEmbeddedMigrations keeps the scan honest against the
// real files: every table a service migration creates or alters must be found.
func TestTouchedTablesFromEmbeddedMigrations(t *testing.T) {
	tables, err := touchedTables(migrations.Notification())
	if err != nil {
		t.Fatalf("touchedTables: %v", err)
	}
	found := map[string]bool{}
	for _, table := range tables {
		found[table] = true
	}
	for _, table := range []string{
		"dead_letters", "job_instruction_outcomes", "notification_preferences",
		"platform_canned_replies", "platform_ivr_prompts", "platform_sms_templates",
		"platform_voice_calls", "push_devices", "whatsapp_accounts", "campaigns",
	} {
		if !found[table] {
			t.Errorf("notification migration scan missed %s (found %v)", table, tables)
		}
	}
}
