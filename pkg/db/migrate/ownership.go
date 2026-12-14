package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strings"
)

// The ownership preflight runs before the first migration: Postgres checks
// ownership before IF NOT EXISTS, so an admin-owned table fails even a no-op
// ALTER. Table names come from the migrations themselves; unknown names are
// harmless because only existing tables are checked.

const (
	identifier    = `("?[A-Za-z_][A-Za-z0-9_$]*"?)`
	schemaQualify = `(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?`
)

var tablePatterns = []*regexp.Regexp{
	tablePattern(`create\s+table\s+(?:if\s+not\s+exists\s+)?(?:only\s+)?`),
	tablePattern(`alter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?`),
	tablePattern(`update\s+(?:only\s+)?`),
	tablePattern(`insert\s+into\s+`),
	tablePattern(`delete\s+from\s+(?:only\s+)?`),
}

func tablePattern(statement string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + statement + schemaQualify + identifier)
}

// notATable drops words such as the SET in `ON CONFLICT ... DO UPDATE SET`.
var notATable = map[string]bool{
	"set": true, "only": true, "if": true, "or": true, "nowait": true,
}

func touchedTables(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("list migrations: %w", err)
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		data, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", entry.Name(), err)
		}
		statementText := stripCommentsAndLiterals(string(data))
		for _, pattern := range tablePatterns {
			for _, match := range pattern.FindAllStringSubmatch(statementText, -1) {
				name := strings.ToLower(strings.Trim(match[1], `"`))
				if name == "" || notATable[name] {
					continue
				}
				seen[name] = true
			}
		}
	}

	tables := make([]string, 0, len(seen))
	for name := range seen {
		tables = append(tables, name)
	}
	sort.Strings(tables)
	return tables, nil
}

// stripCommentsAndLiterals keeps double quotes: they quote identifiers, not values.
func stripCommentsAndLiterals(statementText string) string {
	var out strings.Builder
	out.Grow(len(statementText))

	var inLineComment, inBlockComment, inString bool
	for i := 0; i < len(statementText); i++ {
		c := statementText[i]
		switch {
		case inLineComment:
			if c == '\n' {
				inLineComment = false
				out.WriteByte(c)
			}
		case inBlockComment:
			if c == '*' && i+1 < len(statementText) && statementText[i+1] == '/' {
				inBlockComment = false
				i++
			}
		case inString:
			if c == '\'' {
				if i+1 < len(statementText) && statementText[i+1] == '\'' {
					i++
					continue
				}
				inString = false
			}
		default:
			switch {
			case c == '-' && i+1 < len(statementText) && statementText[i+1] == '-':
				inLineComment = true
				i++
			case c == '/' && i+1 < len(statementText) && statementText[i+1] == '*':
				inBlockComment = true
				i++
			case c == '\'':
				inString = true
			default:
				out.WriteByte(c)
			}
		}
	}
	return out.String()
}

func checkTableOwnership(ctx context.Context, db *sql.DB, service string, tables []string, log *slog.Logger) error {
	if len(tables) == 0 {
		return nil
	}

	placeholders := make([]string, len(tables))
	args := make([]any, len(tables))
	for i, table := range tables {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = table
	}
	rows, err := db.QueryContext(ctx, `
SELECT c.relname, pg_get_userbyid(c.relowner), current_user
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public'
  AND c.relkind IN ('r', 'p')
  AND c.relname IN (`+strings.Join(placeholders, ", ")+`)
  AND pg_get_userbyid(c.relowner) <> current_user
ORDER BY c.relname`, args...)
	if err != nil {
		return fmt.Errorf("migrate: %s: check table ownership: %w", service, err)
	}
	defer func() { _ = rows.Close() }()

	var unowned []string
	var role string
	owners := map[string]bool{}
	for rows.Next() {
		var table, owner string
		if err := rows.Scan(&table, &owner, &role); err != nil {
			return fmt.Errorf("migrate: %s: check table ownership: %w", service, err)
		}
		unowned = append(unowned, table)
		owners[owner] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrate: %s: check table ownership: %w", service, err)
	}
	if len(unowned) == 0 {
		return nil
	}

	ownerNames := make([]string, 0, len(owners))
	quotedOwners := make([]string, 0, len(owners))
	for owner := range owners {
		ownerNames = append(ownerNames, owner)
		quotedOwners = append(quotedOwners, fmt.Sprintf("%q", owner))
	}
	sort.Strings(ownerNames)
	sort.Strings(quotedOwners)

	log.Error("schema_ownership_check_failed",
		"tables", strings.Join(unowned, ", "),
		"owners", strings.Join(ownerNames, ", "),
		"role", role,
	)
	return fmt.Errorf(
		"migrate: %s: role %q does not own existing tables %s (owned by %s); migrations change those tables, so an administrator must run ALTER TABLE <table> OWNER TO %s and grant %s the access it needs (see docs/db/MIGRATIONS.md)",
		service, role, strings.Join(unowned, ", "), strings.Join(quotedOwners, ", "), role, role,
	)
}
