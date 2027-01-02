package source

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/idristarwala/agent-factory/internal/obs"
)

const (
	DefaultSQLPageSize = 500
	DefaultSQLMaxRows  = 10000
	DefaultSQLMaxBytes = 8 << 20
	hardSQLMaxRows     = 100000
	hardSQLPageSize    = 5000
	// CatalogSQLMaxRows is the explicit result cap for a loaded typed catalog.
	// It is higher than the 20,000-row discovery scan that used to drop rows.
	CatalogSQLMaxRows  = 100000
	CatalogSQLMaxBytes = 64 << 20
)

// SQLMeta describes one bounded SQL read. Truncation is always explicit.
type SQLMeta struct {
	RowCount   int
	Truncated  bool
	Complete   bool
	NextCursor string
	Warning    string
	PageSize   int
	MaxRows    int
	Bytes      int
}

// SQLPage is one page of a paginated read.
type SQLPage struct {
	Rows []map[string]any
	Meta SQLMeta
}

var forbiddenSQL = []string{
	"insert", "update", "delete", "drop", "alter", "create", "attach", "detach",
	"replace", "truncate", "grant", "revoke", "pragma", "vacuum", "reindex",
	"comment", "merge", "call", "execute", "copy", "into",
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

func readOnlySQLForDB(db *sql.DB, query string, dialect string) error {
	if dialect == "" {
		dialect = dialectFromOpen(db)
	}
	if dialect == "postgres" || dialect == "pgx" {
		return ReadOnlySQLPostgres(query)
	}
	return ReadOnlySQL(query)
}

// dialectFromOpen uses the driver chosen when the connection was opened.
func dialectFromOpen(db *sql.DB) string {
	if db == nil {
		return "sqlite"
	}
	switch db.Driver().(type) {
	case *stdlib.Driver:
		return "postgres"
	default:
		return "sqlite"
	}
}

func sqlDriver(dsn string) string {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") || strings.Contains(lower, "dbname=") {
		return "pgx"
	}
	return "sqlite"
}

func querySQL(db *sql.DB, query string, args []any, timeout time.Duration) ([]map[string]any, error) {
	page, err := QuerySQL(context.Background(), db, query, args, SQLReadOptions{Timeout: timeout})
	if err != nil {
		return nil, err
	}
	return page.Rows, nil
}

// QuerySQLDirect runs a read-only query as written. It does not wrap the query
// in a paging subquery, so JOIN, GROUP BY, and the caller's own LIMIT stay intact.
// Truncation is always reported in Meta.
func QuerySQLDirect(ctx context.Context, db *sql.DB, query string, args []any, opt SQLReadOptions) (SQLPage, error) {
	opt = opt.withCatalogDefaults()
	if err := readOnlySQLForDB(db, query, opt.Dialect); err != nil {
		return SQLPage{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SQLPage{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, strings.TrimRight(strings.TrimSpace(query), ";"), args...)
	if err != nil {
		return SQLPage{}, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return SQLPage{}, err
	}
	out := make([]map[string]any, 0)
	bytes := 0
	truncated := false
	warning := ""
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return SQLPage{}, err
		}
		row := map[string]any{}
		for i, col := range cols {
			row[col] = normalizeSQLValue(raw[i])
		}
		encoded, _ := json.Marshal(row)
		if len(out) >= opt.MaxRows {
			truncated = true
			warning = fmt.Sprintf("SQL source truncated at max_rows=%d", opt.MaxRows)
			break
		}
		if bytes+len(encoded) > opt.MaxBytes && len(out) > 0 {
			truncated = true
			warning = fmt.Sprintf("SQL source truncated at max_bytes=%d", opt.MaxBytes)
			break
		}
		bytes += len(encoded)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return SQLPage{}, err
	}
	if rows.NextResultSet() {
		return SQLPage{}, fmt.Errorf("multiple SQL statements are refused")
	}
	return SQLPage{
		Rows: out,
		Meta: SQLMeta{
			RowCount: len(out), Truncated: truncated, Complete: !truncated,
			Warning: warning, PageSize: opt.PageSize, MaxRows: opt.MaxRows, Bytes: bytes,
		},
	}, nil
}

func (o SQLReadOptions) withCatalogDefaults() SQLReadOptions {
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.PageSize <= 0 {
		o.PageSize = DefaultSQLPageSize
	}
	if o.MaxRows <= 0 {
		o.MaxRows = CatalogSQLMaxRows
	}
	if o.MaxRows > CatalogSQLMaxRows {
		o.MaxRows = CatalogSQLMaxRows
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = CatalogSQLMaxBytes
	}
	return o
}

// SQLReadOptions configures one read-only SQL source scan.
type SQLReadOptions struct {
	Timeout    time.Duration
	PageSize   int
	MaxRows    int
	MaxBytes   int
	Cursor     string
	CursorKeys []string
	OrderBy    []string
	Paginate   bool
	Dialect    string
}

func (o SQLReadOptions) withDefaults() SQLReadOptions {
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.PageSize <= 0 {
		o.PageSize = DefaultSQLPageSize
	}
	if o.PageSize > hardSQLPageSize {
		o.PageSize = hardSQLPageSize
	}
	if o.MaxRows <= 0 {
		o.MaxRows = DefaultSQLMaxRows
	}
	if o.MaxRows > hardSQLMaxRows {
		o.MaxRows = hardSQLMaxRows
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultSQLMaxBytes
	}
	if len(o.OrderBy) == 0 {
		o.OrderBy = append([]string{}, o.CursorKeys...)
	}
	return o
}

// QuerySQL reads a consistent snapshot, auto-paging until MaxRows or completion.
func QuerySQL(ctx context.Context, db *sql.DB, query string, args []any, opt SQLReadOptions) (page SQLPage, err error) {
	opt = opt.withDefaults()
	if err := readOnlySQLForDB(db, query, opt.Dialect); err != nil {
		return SQLPage{}, err
	}
	order, err := sqlOrdering(opt)
	if err != nil {
		return SQLPage{}, err
	}
	_, order.postgres = db.Driver().(*stdlib.Driver)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	defer func() {
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			obs.IncSandboxLimit(obs.SandboxSQL, obs.SandboxTimeout)
		}
	}()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SQLPage{}, err
	}
	defer func() { _ = tx.Rollback() }()

	limit := opt.MaxRows
	if opt.Paginate {
		limit = opt.PageSize
	}
	out := make([]map[string]any, 0)
	size := 0
	cursor := opt.Cursor
	truncated := false
	warning := ""
	next := ""
	for {
		pageLimit := opt.PageSize
		remain := limit - len(out)
		if remain < pageLimit {
			pageLimit = remain
		}
		if pageLimit <= 0 {
			truncated = true
			warning = fmt.Sprintf("SQL source truncated at max_rows=%d", opt.MaxRows)
			break
		}
		page, err := readSQLPage(ctx, tx, query, args, order, cursor, pageLimit)
		if err != nil {
			return SQLPage{}, err
		}
		more := page.more
		for i, row := range page.rows {
			raw, _ := json.Marshal(row)
			if size+len(raw) > opt.MaxBytes && len(out) > 0 {
				truncated = true
				warning = fmt.Sprintf("SQL source truncated at max_bytes=%d", opt.MaxBytes)
				obs.IncSandboxLimit(obs.SandboxSQL, obs.SandboxMemory)
				if i > 0 {
					next = page.cursors[i-1]
				} else {
					next = cursor
				}
				break
			}
			size += len(raw)
			out = append(out, row)
		}
		if truncated {
			break
		}
		if !more {
			next = ""
			break
		}
		next = page.cursors[len(page.cursors)-1]
		cursor = next
		if opt.Paginate {
			truncated = true
			warning = fmt.Sprintf("SQL source page is truncated; next_cursor is set (page_size=%d)", opt.PageSize)
			break
		}
		if len(out) >= opt.MaxRows {
			truncated = true
			warning = fmt.Sprintf("SQL source truncated at max_rows=%d", opt.MaxRows)
			break
		}
	}
	complete := !truncated
	if complete {
		next = ""
	}
	return SQLPage{
		Rows: out,
		Meta: SQLMeta{
			RowCount: len(out), Truncated: truncated, Complete: complete, NextCursor: next,
			Warning: warning, PageSize: opt.PageSize, MaxRows: opt.MaxRows, Bytes: size,
		},
	}, nil
}

// sqlKey is one column of a sort order.
type sqlKey struct {
	column string
	desc   bool
}

func (k sqlKey) String() string {
	if k.desc {
		return k.column + " DESC"
	}
	return k.column
}

// sqlOrder is the sort order of one read and how its pages continue.
type sqlOrder struct {
	keys []sqlKey
	// keyset continues a page after the last row's key values. Without it a
	// page continues by row offset.
	keyset   bool
	postgres bool
}

func parseSQLKey(raw string) (sqlKey, error) {
	if !safeSQLOrder(raw) {
		return sqlKey{}, fmt.Errorf("SQL sort key %q must be a column name with an optional ASC or DESC", raw)
	}
	parts := strings.Fields(raw)
	return sqlKey{column: parts[0], desc: len(parts) == 2 && strings.EqualFold(parts[1], "DESC")}, nil
}

func parseSQLKeys(raw []string) ([]sqlKey, error) {
	var out []sqlKey
	for _, item := range raw {
		if strings.TrimSpace(item) == "" {
			continue
		}
		key, err := parseSQLKey(item)
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, nil
}

// sqlOrdering combines order_by and cursor_keys. Keyset paging only works when
// rows are sorted by exactly the cursor keys, so when order_by asks for another
// order the read keeps that order and pages by offset.
func sqlOrdering(opt SQLReadOptions) (sqlOrder, error) {
	order, err := parseSQLKeys(opt.OrderBy)
	if err != nil {
		return sqlOrder{}, err
	}
	keys, err := parseSQLKeys(opt.CursorKeys)
	if err != nil {
		return sqlOrder{}, err
	}
	if len(keys) == 0 {
		return sqlOrder{keys: order, keyset: len(order) > 0}, nil
	}
	prefix := len(order) <= len(keys)
	for i := 0; prefix && i < len(order); i++ {
		prefix = strings.EqualFold(order[i].column, keys[i].column)
	}
	if prefix {
		return sqlOrder{keys: append(order, keys[len(order):]...), keyset: true}, nil
	}
	sorted := map[string]bool{}
	for _, key := range order {
		sorted[strings.ToLower(key.column)] = true
	}
	for _, key := range keys {
		if !sorted[strings.ToLower(key.column)] {
			order = append(order, key)
		}
	}
	return sqlOrder{keys: order}, nil
}

func (o sqlOrder) clause() string {
	parts := make([]string, len(o.keys))
	for i, key := range o.keys {
		parts[i] = key.String()
	}
	return strings.Join(parts, ", ")
}

// rawKeyPrefix names the helper columns that carry SQLite key values.
const rawKeyPrefix = "af_cursor_key_"

// selectList adds the stored form of each key on SQLite. The driver turns a
// DATETIME column into a Go time, whose text does not compare with what is
// stored. A unary plus drops the declared type, so the stored value comes back.
func (o sqlOrder) selectList() string {
	out := "*"
	if !o.keyset || o.postgres {
		return out
	}
	for i, key := range o.keys {
		out += fmt.Sprintf(", +%s AS %s%d", key.column, rawKeyPrefix, i)
	}
	return out
}

// keyValues returns the cursor values of a row and removes the helper columns.
func (o sqlOrder) keyValues(row map[string]any) ([]any, error) {
	if !o.keyset {
		return nil, nil
	}
	out := make([]any, len(o.keys))
	for i, key := range o.keys {
		name := fmt.Sprintf("%s%d", rawKeyPrefix, i)
		if value, ok := row[name]; ok {
			out[i] = value
			delete(row, name)
			continue
		}
		value, ok := columnValue(row, key.column)
		if !ok {
			return nil, fmt.Errorf("SQL cursor key %s is not a column of the query", key.column)
		}
		out[i] = value
	}
	return out, nil
}

func columnValue(row map[string]any, column string) (any, bool) {
	column = column[strings.LastIndex(column, ".")+1:]
	if value, ok := row[column]; ok {
		return value, true
	}
	for name, value := range row {
		if strings.EqualFold(name, column) {
			return value, true
		}
	}
	return nil, false
}

// after selects rows that sort after the given key values. bind adds one
// argument and returns its placeholder.
func (o sqlOrder) after(values []any, bind func(any) string) string {
	var parts []string
	for i, key := range o.keys {
		var ands []string
		for j := 0; j < i; j++ {
			if values[j] == nil {
				ands = append(ands, o.keys[j].column+" IS NULL")
				continue
			}
			ands = append(ands, o.keys[j].column+" = "+bind(values[j]))
		}
		// PostgreSQL sorts NULL as the largest value and SQLite as the smallest.
		nullsLast := o.postgres != key.desc
		switch {
		case values[i] == nil && nullsLast:
			continue
		case values[i] == nil:
			ands = append(ands, key.column+" IS NOT NULL")
		default:
			op := " > "
			if key.desc {
				op = " < "
			}
			cond := key.column + op + bind(values[i])
			if nullsLast {
				cond = "(" + cond + " OR " + key.column + " IS NULL)"
			}
			ands = append(ands, cond)
		}
		parts = append(parts, "("+strings.Join(ands, " AND ")+")")
	}
	if len(parts) == 0 {
		return "1 = 0"
	}
	return strings.Join(parts, " OR ")
}

type sqlPageRows struct {
	rows []map[string]any
	// cursors holds, for each row, the cursor that continues after it.
	cursors []string
	more    bool
}

func readSQLPage(ctx context.Context, tx *sql.Tx, query string, args []any, order sqlOrder, cursor string, pageLimit int) (sqlPageRows, error) {
	wrapped, wrapArgs, err := wrapSQLPage(query, args, order, cursor, pageLimit+1)
	if err != nil {
		return sqlPageRows{}, err
	}
	rows, err := tx.QueryContext(ctx, wrapped, wrapArgs...)
	if err != nil {
		return sqlPageRows{}, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return sqlPageRows{}, err
	}
	start := offsetFromCursor(cursor)
	out := sqlPageRows{rows: make([]map[string]any, 0, pageLimit)}
	for rows.Next() {
		if len(out.rows) == pageLimit {
			out.more = true
			break
		}
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return sqlPageRows{}, err
		}
		row := map[string]any{}
		for i, col := range cols {
			row[col] = normalizeSQLValue(raw[i])
		}
		keys, err := order.keyValues(row)
		if err != nil {
			return sqlPageRows{}, err
		}
		out.rows = append(out.rows, row)
		out.cursors = append(out.cursors, encodeSQLCursor(keys, start+len(out.rows)))
	}
	return out, rows.Err()
}

func wrapSQLPage(query string, args []any, order sqlOrder, cursor string, limit int) (string, []any, error) {
	inner := strings.TrimRight(strings.TrimSpace(query), ";")
	dollar := order.postgres || strings.Contains(inner, "$1")
	if used := maxDollarPlaceholder(inner); dollar && used < len(args) {
		inner = rewriteQuestionPlaceholders(inner, used)
	}
	wrapped := "SELECT " + order.selectList() + " FROM (" + inner + ") AS af_src"
	wrapArgs := append([]any{}, args...)
	bind := func(value any) string {
		wrapArgs = append(wrapArgs, value)
		if dollar {
			return fmt.Sprintf("$%d", len(wrapArgs))
		}
		return "?"
	}
	offset := 0
	if cursor != "" {
		decoded, err := decodeSQLCursor(cursor)
		if err != nil {
			return "", nil, err
		}
		if order.keyset && len(decoded.Keys) == len(order.keys) {
			wrapped += " WHERE " + order.after(decoded.Keys, bind)
		} else {
			offset = decoded.Offset
		}
	}
	if len(order.keys) > 0 {
		wrapped += " ORDER BY " + order.clause()
	}
	wrapped += fmt.Sprintf(" LIMIT %d", limit)
	if offset > 0 {
		wrapped += fmt.Sprintf(" OFFSET %d", offset)
	}
	return wrapped, wrapArgs, nil
}

func maxDollarPlaceholder(query string) int {
	max := 0
	for i := 0; i < len(query); i++ {
		if query[i] != '$' || i+1 >= len(query) || query[i+1] < '0' || query[i+1] > '9' {
			continue
		}
		n := 0
		j := i + 1
		for j < len(query) && query[j] >= '0' && query[j] <= '9' {
			n = n*10 + int(query[j]-'0')
			j++
		}
		if n > max {
			max = n
		}
	}
	return max
}

func rewriteQuestionPlaceholders(query string, start int) string {
	n := start
	var b strings.Builder
	inSingle, inDouble := false, false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			b.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			b.WriteByte(ch)
			continue
		}
		if ch == '?' && !inSingle && !inDouble {
			if i+1 < len(query) && (query[i+1] == '|' || query[i+1] == '&') {
				b.WriteByte(ch)
				continue
			}
			j := i + 1
			for j < len(query) && (query[j] == ' ' || query[j] == '\t') {
				j++
			}
			if j < len(query) && (query[j] == '\'' || query[j] == '"') {
				b.WriteByte(ch)
				continue
			}
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func safeSQLOrder(key string) bool {
	parts := strings.Fields(key)
	if len(parts) == 1 {
		return safeSQLIdent(parts[0])
	}
	if len(parts) == 2 && safeSQLIdent(parts[0]) {
		dir := strings.ToUpper(parts[1])
		return dir == "ASC" || dir == "DESC"
	}
	return false
}

func safeSQLIdent(key string) bool {
	for i, r := range key {
		if i == 0 && !(unicode.IsLetter(r) || r == '_') {
			return false
		}
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.') {
			return false
		}
	}
	return key != ""
}

type sqlCursor struct {
	Keys   []any `json:"keys,omitempty"`
	Offset int   `json:"offset,omitempty"`
}

func encodeSQLCursor(keys []any, offset int) string {
	raw, _ := json.Marshal(sqlCursor{Keys: keys, Offset: offset})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSQLCursor(cursor string) (sqlCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
	}
	var cur sqlCursor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&cur); err != nil || cur.Offset < 0 {
		return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
	}
	for i, key := range cur.Keys {
		switch value := key.(type) {
		case nil, string, bool:
		case json.Number:
			// An int64 keeps ids above 2^53 exact.
			if n, err := value.Int64(); err == nil {
				cur.Keys[i] = n
			} else if f, err := value.Float64(); err == nil {
				cur.Keys[i] = f
			} else {
				return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
			}
		default:
			return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
		}
	}
	return cur, nil
}

func offsetFromCursor(cursor string) int {
	if cursor == "" {
		return 0
	}
	cur, err := decodeSQLCursor(cursor)
	if err != nil {
		return 0
	}
	return cur.Offset
}

func normalizeSQLValue(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	default:
		return t
	}
}
