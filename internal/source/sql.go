package source

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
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

// ReadOnlySQL refuses mutating or multi-statement queries.
// Comment markers, semicolons, and keywords inside string literals or quoted
// identifiers are not treated as SQL syntax.
func ReadOnlySQL(query string) error {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return fmt.Errorf("query is required")
	}
	stripped := stripSQLComments(trimmed)
	code := sqlCodeMask(stripped)
	if strings.Contains(code, ";") {
		rest := strings.TrimSpace(strings.TrimRight(code, ";"))
		if strings.Contains(rest, ";") {
			return fmt.Errorf("multiple SQL statements are refused")
		}
		code = rest
	}
	first := firstSQLKeyword(code)
	if first != "select" && first != "with" {
		return fmt.Errorf("SQL sources may only run SELECT or WITH queries")
	}
	lower := strings.ToLower(code)
	for _, word := range forbiddenSQL {
		if containsSQLWord(lower, word) {
			return fmt.Errorf("SQL sources refuse %s", word)
		}
	}
	return nil
}

func stripSQLComments(query string) string {
	var b strings.Builder
	i := 0
	for i < len(query) {
		if end, ok := skipSQLLiteral(query, i); ok {
			b.WriteString(query[i:end])
			i = end
			continue
		}
		if i+1 < len(query) && query[i] == '-' && query[i+1] == '-' {
			i += 2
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
			if i+1 < len(query) {
				i += 2
			} else {
				i = len(query)
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(query[i])
		i++
	}
	return b.String()
}

// sqlCodeMask copies SQL and blanks the insides of string literals and quoted
// identifiers so later scans only see real syntax.
func sqlCodeMask(query string) string {
	out := []byte(query)
	i := 0
	for i < len(query) {
		end, ok := skipSQLLiteral(query, i)
		if !ok {
			i++
			continue
		}
		for j := i; j < end && j < len(out); j++ {
			out[j] = ' '
		}
		i = end
	}
	return string(out)
}

func skipSQLLiteral(query string, i int) (int, bool) {
	if i >= len(query) {
		return i, false
	}
	switch query[i] {
	case '\'', '"', '`':
		quote := query[i]
		j := i + 1
		for j < len(query) {
			if query[j] == quote {
				if j+1 < len(query) && query[j+1] == quote {
					j += 2
					continue
				}
				return j + 1, true
			}
			j++
		}
		return len(query), true
	case '$':
		tag, next, ok := dollarQuoteTag(query, i)
		if !ok {
			return i, false
		}
		close := "$" + tag + "$"
		idx := strings.Index(query[next:], close)
		if idx < 0 {
			return len(query), true
		}
		return next + idx + len(close), true
	}
	return i, false
}

func dollarQuoteTag(query string, i int) (string, int, bool) {
	if i >= len(query) || query[i] != '$' {
		return "", i, false
	}
	j := i + 1
	for j < len(query) && (unicode.IsLetter(rune(query[j])) || unicode.IsDigit(rune(query[j])) || query[j] == '_') {
		j++
	}
	if j < len(query) && query[j] == '$' {
		return query[i+1 : j], j + 1, true
	}
	return "", i, false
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
	if err := ReadOnlySQL(query); err != nil {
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
func QuerySQL(ctx context.Context, db *sql.DB, query string, args []any, opt SQLReadOptions) (SQLPage, error) {
	opt = opt.withDefaults()
	if err := ReadOnlySQL(query); err != nil {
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

	limit := opt.MaxRows
	if opt.Paginate {
		limit = opt.PageSize
	}
	out := make([]map[string]any, 0)
	bytes := 0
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
		rows, pageNext, more, err := readSQLPage(ctx, tx, query, args, opt, cursor, pageLimit)
		if err != nil {
			return SQLPage{}, err
		}
		for _, row := range rows {
			raw, _ := json.Marshal(row)
			if bytes+len(raw) > opt.MaxBytes && len(out) > 0 {
				truncated = true
				warning = fmt.Sprintf("SQL source truncated at max_bytes=%d", opt.MaxBytes)
				next = cursor
				more = true
				break
			}
			bytes += len(raw)
			out = append(out, row)
		}
		if truncated {
			break
		}
		if !more {
			next = ""
			break
		}
		next = pageNext
		cursor = pageNext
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
			Warning: warning, PageSize: opt.PageSize, MaxRows: opt.MaxRows, Bytes: bytes,
		},
	}, nil
}

func readSQLPage(ctx context.Context, tx *sql.Tx, query string, args []any, opt SQLReadOptions, cursor string, pageLimit int) ([]map[string]any, string, bool, error) {
	wrapped, wrapArgs, err := wrapSQLPage(query, args, opt, cursor, pageLimit+1)
	if err != nil {
		return nil, "", false, err
	}
	rows, err := tx.QueryContext(ctx, wrapped, wrapArgs...)
	if err != nil {
		return nil, "", false, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, "", false, err
	}
	out := make([]map[string]any, 0, pageLimit)
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, "", false, err
		}
		row := map[string]any{}
		for i, col := range cols {
			row[col] = normalizeSQLValue(raw[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, "", false, err
	}
	more := len(out) > pageLimit
	if more {
		out = out[:pageLimit]
	}
	next := ""
	if more && len(out) > 0 {
		next = encodeSQLCursor(out[len(out)-1], cursorKeys(opt), offsetFromCursor(cursor)+len(out))
	}
	return out, next, more, nil
}

func wrapSQLPage(query string, args []any, opt SQLReadOptions, cursor string, limit int) (string, []any, error) {
	inner := strings.TrimRight(strings.TrimSpace(query), ";")
	keys := cursorKeys(opt)
	wrapped := "SELECT * FROM (" + inner + ") AS af_src"
	wrapArgs := append([]any{}, args...)
	offset := 0
	useKeyset := false
	if cursor != "" {
		decoded, err := decodeSQLCursor(cursor)
		if err != nil {
			return "", nil, err
		}
		if len(keys) > 0 && len(decoded.Keys) == len(keys) {
			clause, keyArgs := keysetPredicate(keys, decoded.Keys)
			wrapped += " WHERE " + clause
			wrapArgs = append(wrapArgs, keyArgs...)
			useKeyset = true
		} else {
			offset = decoded.Offset
		}
	}
	if len(opt.OrderBy) > 0 {
		wrapped += " ORDER BY " + joinIdents(opt.OrderBy)
	} else if len(keys) > 0 {
		wrapped += " ORDER BY " + joinIdents(keys)
	}
	wrapped += fmt.Sprintf(" LIMIT %d", limit)
	if offset > 0 && !useKeyset {
		wrapped += fmt.Sprintf(" OFFSET %d", offset)
	}
	if strings.Contains(inner, "$1") {
		wrapped = rewriteQuestionPlaceholders(wrapped, maxDollarPlaceholder(inner))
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

func cursorKeys(opt SQLReadOptions) []string {
	if len(opt.CursorKeys) > 0 {
		return opt.CursorKeys
	}
	return opt.OrderBy
}

func keysetPredicate(keys []string, values []any) (string, []any) {
	var parts []string
	var args []any
	for i := range keys {
		var ands []string
		for j := 0; j < i; j++ {
			ands = append(ands, keys[j]+" = ?")
			args = append(args, values[j])
		}
		ands = append(ands, keys[i]+" > ?")
		args = append(args, values[i])
		parts = append(parts, "("+strings.Join(ands, " AND ")+")")
	}
	return strings.Join(parts, " OR "), args
}

func joinIdents(keys []string) string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" || !safeSQLOrder(key) {
			continue
		}
		out = append(out, key)
	}
	return strings.Join(out, ", ")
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

func encodeSQLCursor(row map[string]any, keys []string, offset int) string {
	cur := sqlCursor{Offset: offset}
	for _, key := range keys {
		cur.Keys = append(cur.Keys, row[key])
	}
	raw, _ := json.Marshal(cur)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSQLCursor(cursor string) (sqlCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
	}
	var cur sqlCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return sqlCursor{}, fmt.Errorf("invalid SQL cursor")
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
