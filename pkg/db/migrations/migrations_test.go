package migrations

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var migrationFilePattern = regexp.MustCompile(`^(\d{5})_[a-z0-9_]+\.sql$`)

var (
	createExtensionPattern = regexp.MustCompile(`(?mi)\bCREATE\s+EXTENSION\b`)
	sqlStringLiteral       = regexp.MustCompile(`'(?:[^']|'')*'`)
	sqlLineComment         = regexp.MustCompile(`(?m)--.*$`)
)

// statementText drops the parts of a migration that are documentation rather
// than SQL: line comments (the baselines explain why they do not install
// extensions) and string literals (a RAISE message can quote the admin
// command). Comments go first, so an apostrophe in one cannot open a literal.
func statementText(content string) string {
	content = sqlLineComment.ReplaceAllString(content, "")
	return sqlStringLiteral.ReplaceAllString(content, "''")
}

func serviceFiles(t *testing.T) map[string]fs.FS {
	t.Helper()
	return map[string]fs.FS{
		"dispatch":     Dispatch(),
		"notification": Notification(),
		"tracking":     Tracking(),
	}
}

// Versions come from the file names, so a duplicate or a gap in the sequence is
// a mistake that would make goose apply the wrong file or refuse to run.
func TestMigrationFilesAreOrdered(t *testing.T) {
	for service, fsys := range serviceFiles(t) {
		t.Run(service, func(t *testing.T) {
			entries, err := fs.ReadDir(fsys, ".")
			if err != nil {
				t.Fatalf("read migrations: %v", err)
			}

			var versions []int64
			seen := map[int64]string{}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
					continue
				}
				match := migrationFilePattern.FindStringSubmatch(entry.Name())
				if match == nil {
					t.Errorf("file %q does not follow 00001_snake_case_name.sql", entry.Name())
					continue
				}
				version, err := strconv.ParseInt(match[1], 10, 64)
				if err != nil {
					t.Errorf("file %q: unreadable version: %v", entry.Name(), err)
					continue
				}
				if other, ok := seen[version]; ok {
					t.Errorf("version %05d is used by both %q and %q", version, other, entry.Name())
				}
				seen[version] = entry.Name()
				versions = append(versions, version)
			}

			if len(versions) == 0 {
				t.Fatal("no migrations embedded for this service")
			}
			// goose applies migrations in file-name order, so the sequence has to
			// start at 1 and be contiguous.
			for i, version := range versions {
				if want := int64(i + 1); version != want {
					t.Fatalf("version sequence is not contiguous: position %d is %05d, want %05d", i, version, want)
				}
			}
			if first := entries[0].Name(); !strings.HasPrefix(first, "00001_baseline.sql") {
				t.Errorf("first migration is %q, want 00001_baseline.sql", first)
			}
		})
	}
}

func TestMigrationFilesDeclareUpWithGoose(t *testing.T) {
	for service, fsys := range serviceFiles(t) {
		t.Run(service, func(t *testing.T) {
			err := fs.WalkDir(fsys, ".", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".sql") {
					return err
				}
				content, readErr := fs.ReadFile(fsys, path)
				if readErr != nil {
					t.Errorf("read %s: %v", path, readErr)
					return nil
				}
				if !strings.Contains(string(content), "-- +goose Up") {
					t.Errorf("%s has no -- +goose Up section", path)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("walk migrations: %v", err)
			}
		})
	}
}

// The services run as limited roles that own their tables but are not
// superusers, so CREATE EXTENSION would fail at startup. Extensions are an
// administrator's job; the tracking baseline only reports the command.
func TestMigrationsDoNotCreateExtensions(t *testing.T) {
	// Stripping comments and literals must not hide a real statement.
	if !createExtensionPattern.MatchString(statementText("-- note\nCREATE EXTENSION timescaledb;")) {
		t.Fatal("the CREATE EXTENSION check does not detect a statement")
	}
	for service, fsys := range serviceFiles(t) {
		t.Run(service, func(t *testing.T) {
			err := fs.WalkDir(fsys, ".", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".sql") {
					return err
				}
				content, readErr := fs.ReadFile(fsys, path)
				if readErr != nil {
					t.Errorf("read %s: %v", path, readErr)
					return nil
				}
				// Only a statement counts: the tracking baseline quotes the
				// admin command in a RAISE message and in a comment.
				if match := createExtensionPattern.FindString(statementText(string(content))); match != "" {
					t.Errorf("%s issues a %s statement", path, match)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("walk migrations: %v", err)
			}
		})
	}
}
