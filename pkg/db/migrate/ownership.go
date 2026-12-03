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

// Table ownership is checked before the first migration of a service. A service
// role only owns the tables it created itself, and Postgres checks ownership
// before it checks whether a column already exists, so an admin-owned table
// makes `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` fail with "must be owner of
// table" even when the column is already there. Failing in the runner with the
// table names and the fix is clearer than a failed migration, and it happens
// before anything is written.
//
// The table list is read from the migrations rather than kept in a second list,
// so a new file is covered automatically. The scan is deliberately simple: it
// strips comments and string literals, then looks for the statements that name
// a table. Schema-qualified names are treated as the bare table name, and
// unknown names are harmless because only tables that already exist are
// considered.

const identifier = `("?[A-Za-z_][A-Za-z0-9_$]*"?)`

var tablePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?(?:only\s+)?(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?` + identifier),
	regexp.MustCompile(`(?i)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?` + identifier),
	regexp.MustCompile(`(?i)\bupdate\s+(?:only\s+)?(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?` + identifier),
	regexp.MustCompile(`(?i)\binsert\s+into\s+(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?` + identifier),
	regexp.MustCompile(`(?i)\bdelete\s+from\s+(?:only\s+)?(?:[A-Za-z_][A-Za-z0-9_$]*\s*\.\s*)?` + identifier),
}

// notATable filters the words that follow UPDATE in statements such as
// `ON CONFLICT ... DO UPDATE SET`, which are not table names.
var notATable = map[string]bool{
	"set": true, "only": true, "if": true, "or": true, "nowait": true,
}

func touchedTables(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		data, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, err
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

// stripCommentsAndLiterals removes -- and /* */ comments and single-quoted
// string contents, so prose that mentions "ALTER TABLE" cannot be mistaken for
// a statement. Double quotes are kept: they quote identifiers, not values.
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
					i++ // escaped quote; stay in the string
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

// checkTableOwnership fails when a table the migrations touch exists and is
// owned by some other role. Tables that do not exist yet are ignored: the
// service role is about to create and own them.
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
	defer rows.Close()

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

	// The offending tables can have different owners (some created by an
	// administrator, some by an earlier role), so report all of them rather
	// than whichever row came last.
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
