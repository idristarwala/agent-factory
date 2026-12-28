package source

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

const maxSQLRows = 100

var forbiddenSQL = []string{
	"insert", "update", "delete", "drop", "alter", "create", "attach", "detach",
	"replace", "truncate", "grant", "revoke", "pragma", "vacuum", "reindex",
	"comment", "merge", "call", "execute", "copy", "into",
}

// ReadOnlySQL refuses mutating or multi-statement queries.
func ReadOnlySQL(query string) error {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return fmt.Errorf("query is required")
	}
	stripped := stripSQLComments(trimmed)
	if strings.Contains(stripped, ";") {
		rest := strings.TrimSpace(strings.TrimRight(stripped, ";"))
		if strings.Contains(rest, ";") {
			return fmt.Errorf("multiple SQL statements are refused")
		}
		stripped = rest
	}
	first := firstSQLKeyword(stripped)
	if first != "select" && first != "with" {
		return fmt.Errorf("SQL sources may only run SELECT or WITH queries")
	}
	lower := strings.ToLower(stripped)
	for _, word := range forbiddenSQL {
		if containsSQLWord(lower, word) {
			return fmt.Errorf("SQL sources refuse %s", word)
		}
	}
	return nil
}

func stripSQLComments(query string) string {
	var b strings.Builder
	for i := 0; i < len(query); i++ {
		if i+1 < len(query) && query[i] == '-' && query[i+1] == '-' {
			for i < len(query) && query[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(query) && query[i] == '/' && query[i+1] == '*' {
			i += 2
			for i+1 < len(query) && !(query[i] == '*' && query[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func firstSQLKeyword(query string) string {
	fields := strings.Fields(query)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(strings.Trim(fields[0], "();"))
}

func containsSQLWord(query, word string) bool {
	start := 0
	for {
		idx := strings.Index(query[start:], word)
		if idx < 0 {
			return false
		}
		idx += start
		before := idx == 0 || !isSQLIdent(rune(query[idx-1]))
		after := idx+len(word) == len(query) || !isSQLIdent(rune(query[idx+len(word)]))
		if before && after {
			return true
		}
		start = idx + len(word)
	}
}

func isSQLIdent(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func sqlDriver(dsn string) string {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") || strings.Contains(lower, "dbname=") {
		return "pgx"
	}
	return "sqlite"
}

func querySQL(db *sql.DB, query string, args []any, timeout time.Duration) ([]map[string]any, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0)
	for rows.Next() {
		if len(out) >= maxSQLRows {
			break
		}
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, col := range cols {
			row[col] = normalizeSQLValue(raw[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeSQLValue(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	default:
		return t
	}
}
