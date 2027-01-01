package investigate

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/source"
	_ "modernc.org/sqlite"
)

// Query runs one read-only SELECT or WITH against the named tables.
// Writes, DDL, ATTACH, and multiple statements are refused.
func (d *CurrentRecords) Query(query string, lim Limits) (QueryResult, error) {
	if d == nil {
		return QueryResult{}, fmt.Errorf("dataset is required")
	}
	if err := source.ReadOnlySQL(query); err != nil {
		return QueryResult{}, err
	}
	lim = lim.withDefaults()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(lim.TimeoutMS)*time.Millisecond)
	defer cancel()

	db, err := sql.Open("sqlite", "file:investigate?mode=memory")
	if err != nil {
		return QueryResult{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	for _, table := range d.Tables() {
		if err := loadTable(ctx, db, table); err != nil {
			return QueryResult{}, err
		}
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return QueryResult{}, fmt.Errorf("sql exceeded %d ms", lim.TimeoutMS)
		}
		return QueryResult{}, err
	}
	defer rows.Close()
	colNames, err := rows.Columns()
	if err != nil {
		return QueryResult{}, err
	}
	var out []map[string]any
	bytes := 0
	truncated := false
	warning := ""
	for rows.Next() {
		if len(out) >= lim.MaxRows {
			truncated = true
			warning = fmt.Sprintf("sql result truncated at %d rows", lim.MaxRows)
			break
		}
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return QueryResult{}, err
		}
		row := map[string]any{}
		for i, name := range colNames {
			if forbiddenColumn(name) {
				continue
			}
			row[name] = sqlCell(vals[i])
			bytes += len(fmt.Sprint(row[name]))
		}
		if bytes > lim.MaxBytes {
			truncated = true
			warning = fmt.Sprintf("sql result truncated at %d bytes", lim.MaxBytes)
			break
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		if ctx.Err() != nil {
			return QueryResult{}, fmt.Errorf("sql exceeded %d ms", lim.TimeoutMS)
		}
		return QueryResult{}, err
	}
	return QueryResult{Rows: out, RowCount: len(out), Truncated: truncated, Warning: warning}, nil
}

func loadTable(ctx context.Context, db *sql.DB, table Table) error {
	if len(table.Columns) == 0 {
		_, err := db.ExecContext(ctx, `CREATE TABLE `+quoteIdent(table.Name)+` (id TEXT)`)
		return err
	}
	cols := make([]string, len(table.Columns))
	quoted := make([]string, len(table.Columns))
	placeholders := make([]string, len(table.Columns))
	for i, name := range table.Columns {
		quoted[i] = quoteIdent(name)
		cols[i] = quoted[i] + " TEXT"
		placeholders[i] = "?"
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE `+quoteIdent(table.Name)+` (`+strings.Join(cols, ",")+`)`); err != nil {
		return err
	}
	stmt := `INSERT INTO ` + quoteIdent(table.Name) + `(` + strings.Join(quoted, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`
	for _, rec := range table.Rows {
		args := make([]any, len(table.Columns))
		for i, name := range table.Columns {
			value, ok := lookup(rec, name)
			if !ok || value == nil {
				args[i] = nil
				continue
			}
			args[i] = fmt.Sprint(value)
		}
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return nil
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func lookup(row map[string]any, name string) (any, bool) {
	if value, ok := row[name]; ok {
		return value, true
	}
	want := strings.ToLower(name)
	for key, value := range row {
		if strings.ToLower(key) == want {
			return value, true
		}
	}
	return nil, false
}

func sqlCell(value any) any {
	switch v := value.(type) {
	case nil:
		return nil
	case []byte:
		return string(v)
	default:
		return v
	}
}
