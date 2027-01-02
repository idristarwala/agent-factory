package investigate

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/source"
	_ "modernc.org/sqlite"
)

// Query runs one read-only SELECT or WITH against the named tables.
// Writes, DDL, ATTACH, and multiple statements are refused.
func (d *CurrentRecords) Query(ctx context.Context, query string, lim Limits) (QueryResult, error) {
	if d == nil {
		return QueryResult{}, fmt.Errorf("dataset is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return QueryResult{}, err
	}
	if err := source.ReadOnlySQL(query); err != nil {
		return QueryResult{}, err
	}
	lim = lim.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(lim.TimeoutMS)*time.Millisecond)
	defer cancel()

	db, err := sql.Open("sqlite", ":memory:")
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
		if err := ctx.Err(); err != nil {
			return QueryResult{}, fmt.Errorf("sql exceeded %d ms", lim.TimeoutMS)
		}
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
			if hiddenColumn(d.hidden, name) {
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
	types := inferColumnTypes(table)
	for i, name := range table.Columns {
		quoted[i] = quoteIdent(name)
		cols[i] = quoted[i] + " " + types[name]
		placeholders[i] = "?"
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE `+quoteIdent(table.Name)+` (`+strings.Join(cols, ",")+`)`); err != nil {
		return err
	}
	stmt := `INSERT INTO ` + quoteIdent(table.Name) + `(` + strings.Join(quoted, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`
	for _, rec := range table.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		args := make([]any, len(table.Columns))
		for i, name := range table.Columns {
			value, ok := lookup(rec, name)
			if !ok || value == nil {
				args[i] = nil
				continue
			}
			args[i] = sqlValue(value, types[name])
		}
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return nil
}

func inferColumnTypes(table Table) map[string]string {
	out := map[string]string{}
	for _, name := range table.Columns {
		sawInt, sawReal, sawOther := false, false, false
		for _, row := range table.Rows {
			value, ok := lookup(row, name)
			if !ok || value == nil {
				continue
			}
			switch typedNumber(value) {
			case "INTEGER":
				sawInt = true
			case "REAL":
				sawReal = true
			default:
				sawOther = true
			}
		}
		switch {
		case sawOther || (!sawInt && !sawReal):
			out[name] = "TEXT"
		case sawReal:
			out[name] = "REAL"
		default:
			out[name] = "INTEGER"
		}
	}
	return out
}

func typedNumber(value any) string {
	switch v := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "INTEGER"
	case float32:
		if float64(v) == float64(int64(v)) {
			return "INTEGER"
		}
		return "REAL"
	case float64:
		if v == float64(int64(v)) {
			return "INTEGER"
		}
		return "REAL"
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return ""
		}
		if !plainDecimal(text) {
			return "TEXT"
		}
		if _, err := strconv.ParseInt(text, 10, 64); err == nil {
			return "INTEGER"
		}
		if !strings.Contains(text, ".") {
			return "TEXT"
		}
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return "REAL"
		}
		return "TEXT"
	default:
		return "TEXT"
	}
}

func plainDecimal(text string) bool {
	if text == "" || strings.ContainsAny(text, "eE") {
		return false
	}
	if text == "NaN" || text == "+Inf" || text == "-Inf" || text == "Inf" {
		return false
	}
	start := 0
	if text[0] == '+' || text[0] == '-' {
		start = 1
	}
	if start >= len(text) {
		return false
	}
	digits := text[start:]
	if digits[0] == '0' && len(digits) > 1 && digits[1] != '.' {
		return false
	}
	return true
}

func sqlValue(value any, kind string) any {
	switch kind {
	case "INTEGER":
		switch v := value.(type) {
		case int:
			return int64(v)
		case int64:
			return v
		case float64:
			return int64(v)
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err == nil {
				return n
			}
		}
	case "REAL":
		switch v := value.(type) {
		case float64:
			return v
		case float32:
			return float64(v)
		case int:
			return float64(v)
		case int64:
			return float64(v)
		case string:
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err == nil {
				return n
			}
		}
	}
	return fmt.Sprint(value)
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
