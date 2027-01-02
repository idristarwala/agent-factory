package source

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// Catalog is one typed, multi-table SQLite database loaded from records.
// Agent queries run through QuerySQLDirect and ReadOnlySQL.
type Catalog struct {
	DB      *sql.DB
	Schema  CatalogSchema
	Aliases map[string]map[string]string
}

var catalogSeq atomic.Uint64
var catalogLoads atomic.Uint64
var catalogOpen atomic.Uint64

// CatalogLoads is how many catalogs have been built. Tests use it to check reuse.
func CatalogLoads() uint64 { return catalogLoads.Load() }

// OpenCatalogs is how many catalog databases are still open.
func OpenCatalogs() uint64 { return catalogOpen.Load() }

// LoadCatalog infers types, writes named tables, and keeps a records union so
// existing single-table queries still run.
func LoadCatalog(records []map[string]any, schema CatalogSchema, timeFields []string) (*Catalog, error) {
	if err := refuseCaseCollisions(records); err != nil {
		return nil, err
	}
	if len(schema.Tables) == 0 {
		inferred, err := InferCatalog(records, timeFields)
		if err != nil {
			return nil, err
		}
		schema = inferred
	}
	groups, _, err := NamedTables(records)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("afcatalog%d", catalogSeq.Add(1))
	db, err := sql.Open("sqlite", "file:"+name+"?mode=memory&cache=shared")
	if err != nil {
		return nil, err
	}
	catalogOpen.Add(1)
	catalog := &Catalog{DB: db, Schema: schema, Aliases: map[string]map[string]string{}}
	if err := catalog.write(groups, records); err != nil {
		_ = catalog.Close()
		return nil, err
	}
	if err := hardenCatalog(db); err != nil {
		_ = catalog.Close()
		return nil, err
	}
	catalogLoads.Add(1)
	return catalog, nil
}

func hardenCatalog(db *sql.DB) error {
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := sqlite.Limit(conn, sqlitelib.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), "PRAGMA query_only = ON")
	return err
}

func (c *Catalog) write(groups map[string][]map[string]any, records []map[string]any) error {
	tx, err := c.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	unionCols := unionColumns(c.Schema)
	if err := createTypedTable(tx, "records", unionCols); err != nil {
		return err
	}
	c.Aliases["records"] = keywordAliases(unionCols)

	for _, table := range c.Schema.Tables {
		if strings.EqualFold(table.Name, "records") && len(c.Schema.Tables) == 1 {
			continue
		}
		if strings.EqualFold(table.Name, "records") {
			continue
		}
		if err := createTypedTable(tx, table.Name, table.Columns); err != nil {
			return err
		}
		c.Aliases[table.Name] = keywordAliases(table.Columns)
		if err := insertCatalogRows(tx, table.Name, table.Columns, groups[table.Name], c.Aliases[table.Name]); err != nil {
			return err
		}
	}
	if len(c.Schema.Tables) == 1 && strings.EqualFold(c.Schema.Tables[0].Name, "records") {
		if err := insertCatalogRows(tx, "records", c.Schema.Tables[0].Columns, groups["records"], c.Aliases["records"]); err != nil {
			return err
		}
	} else {
		if err := insertUnionRows(tx, unionCols, records, c.Aliases["records"]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func unionColumns(schema CatalogSchema) []ColumnSchema {
	byFold := map[string]ColumnSchema{}
	order := []string{}
	for _, table := range schema.Tables {
		for _, col := range table.Columns {
			folded := strings.ToLower(col.Name)
			prev, ok := byFold[folded]
			if !ok {
				byFold[folded] = col
				order = append(order, folded)
				continue
			}
			if prev.Type != col.Type {
				prev.Type = TypeText
				prev.Warning = fmt.Sprintf("column %s mixed types across tables; stored as TEXT", prev.Name)
				byFold[folded] = prev
			}
		}
	}
	out := make([]ColumnSchema, 0, len(order))
	for _, folded := range order {
		out = append(out, byFold[folded])
	}
	return out
}

func createTypedTable(tx *sql.Tx, name string, cols []ColumnSchema) error {
	if _, err := safeTableName(name); err != nil {
		return err
	}
	parts := make([]string, 0, len(cols)*2)
	seen := map[string]bool{}
	for _, col := range cols {
		seen[strings.ToLower(col.Name)] = true
	}
	for _, col := range cols {
		ident := quoteIdent(col.Name)
		parts = append(parts, ident+" "+sqliteDecl(col.Type))
		if alias := keywordAlias(col.Name, seen); alias != "" {
			parts = append(parts, quoteIdent(alias)+" "+sqliteDecl(col.Type))
			seen[strings.ToLower(alias)] = true
		}
	}
	if !seen["id"] {
		parts = append([]string{`"id" TEXT`}, parts...)
	}
	if len(parts) == 0 {
		parts = append(parts, `"id" TEXT`)
	}
	_, err := tx.Exec(`CREATE TABLE ` + quoteIdent(name) + ` (` + strings.Join(parts, ",") + `)`)
	return err
}

func sqliteDecl(typ string) string {
	switch typ {
	case TypeInteger, TypeBoolean:
		return "INTEGER"
	case TypeReal:
		return "REAL"
	default:
		return "TEXT"
	}
}

func insertCatalogRows(tx *sql.Tx, table string, cols []ColumnSchema, rows []map[string]any, aliases map[string]string) error {
	names, sources := loadColumns(cols, aliases)
	hasID := false
	for _, name := range sources {
		if strings.EqualFold(name, "id") {
			hasID = true
			break
		}
	}
	if !hasID {
		names = append([]string{"id"}, names...)
		sources = append([]string{"id"}, sources...)
	}
	if len(names) == 0 {
		return nil
	}
	placeholders := make([]string, len(names))
	quoted := make([]string, len(names))
	for i, name := range names {
		placeholders[i] = "?"
		quoted[i] = quoteIdent(name)
	}
	stmt, err := tx.Prepare(`INSERT INTO ` + quoteIdent(table) + ` (` + strings.Join(quoted, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	types := columnTypes(cols)
	for i, rec := range rows {
		args := make([]any, len(names))
		for j, source := range sources {
			value, present := lookupFold(rec, source)
			if strings.EqualFold(source, "id") && (!present || strings.TrimSpace(fmt.Sprint(value)) == "" || fmt.Sprint(value) == "<nil>") {
				args[j] = fmt.Sprintf("row-%d", i+1)
				continue
			}
			if !present || value == nil {
				args[j] = nil
				continue
			}
			converted, ok := ConvertTypedValue(value, types[strings.ToLower(source)])
			if !ok {
				converted = strings.TrimSpace(fmt.Sprint(value))
			}
			args[j] = converted
		}
		if _, err := stmt.Exec(args...); err != nil {
			return err
		}
	}
	return nil
}

func insertUnionRows(tx *sql.Tx, cols []ColumnSchema, records []map[string]any, aliases map[string]string) error {
	return insertCatalogRows(tx, "records", cols, records, aliases)
}

func loadColumns(cols []ColumnSchema, aliases map[string]string) (names, sources []string) {
	for _, col := range cols {
		names = append(names, col.Name)
		sources = append(sources, col.Name)
		if alias := aliases[col.Name]; alias != "" {
			names = append(names, alias)
			sources = append(sources, col.Name)
		}
	}
	return names, sources
}

func columnTypes(cols []ColumnSchema) map[string]string {
	out := map[string]string{}
	for _, col := range cols {
		out[strings.ToLower(col.Name)] = col.Type
	}
	return out
}

func keywordAliases(cols []ColumnSchema) map[string]string {
	taken := map[string]bool{"id": true}
	for _, col := range cols {
		taken[strings.ToLower(col.Name)] = true
	}
	aliases := map[string]string{}
	for _, col := range cols {
		if alias := keywordAlias(col.Name, taken); alias != "" {
			aliases[col.Name] = alias
			taken[strings.ToLower(alias)] = true
		}
	}
	return aliases
}

func keywordAlias(name string, taken map[string]bool) string {
	if !sqliteKeyword(name) {
		return ""
	}
	base := "sql_" + strings.ToLower(name)
	alias := base
	for n := 2; taken[strings.ToLower(alias)]; n++ {
		alias = fmt.Sprintf("%s_%d", base, n)
	}
	return alias
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Query runs one read-only statement against the loaded catalog.
func (c *Catalog) Query(ctx context.Context, query string, opt SQLReadOptions) (SQLPage, error) {
	if c == nil || c.DB == nil {
		return SQLPage{}, fmt.Errorf("catalog is closed")
	}
	opt.Dialect = "sqlite"
	return QuerySQLDirect(ctx, c.DB, query, nil, opt)
}

// Close releases the catalog database.
func (c *Catalog) Close() error {
	if c == nil {
		return nil
	}
	var err error
	if c.DB != nil {
		err = c.DB.Close()
		c.DB = nil
		catalogOpen.Add(^uint64(0))
	}
	return err
}

// RestoreAliases copies a keyword alias back to the original column name.
func RestoreAliases(row map[string]any, aliases map[string]string) {
	for original, alias := range aliases {
		if _, exists := row[original]; exists {
			continue
		}
		for key, value := range row {
			if strings.EqualFold(key, alias) {
				row[original] = value
				break
			}
		}
	}
}

// CatalogQueryOptions is the explicit discovery read limit.
func CatalogQueryOptions(maxRows int) SQLReadOptions {
	if maxRows <= 0 {
		maxRows = CatalogSQLMaxRows
	}
	return SQLReadOptions{Timeout: 15 * time.Second, MaxRows: maxRows, MaxBytes: CatalogSQLMaxBytes}
}

var sqliteKeywordSet = map[string]struct{}{
	"abort": {}, "action": {}, "add": {}, "after": {}, "all": {}, "alter": {}, "always": {}, "analyze": {}, "and": {}, "as": {}, "asc": {}, "attach": {}, "autoincrement": {},
	"before": {}, "begin": {}, "between": {}, "by": {}, "cascade": {}, "case": {}, "cast": {}, "check": {}, "collate": {}, "column": {}, "commit": {}, "conflict": {}, "constraint": {}, "create": {}, "cross": {}, "current": {}, "current_date": {}, "current_time": {}, "current_timestamp": {},
	"database": {}, "default": {}, "deferrable": {}, "deferred": {}, "delete": {}, "desc": {}, "detach": {}, "distinct": {}, "do": {}, "drop": {},
	"each": {}, "else": {}, "end": {}, "escape": {}, "except": {}, "exclude": {}, "exclusive": {}, "exists": {}, "explain": {},
	"fail": {}, "filter": {}, "first": {}, "following": {}, "for": {}, "foreign": {}, "from": {}, "full": {},
	"generated": {}, "glob": {}, "group": {}, "groups": {},
	"having": {},
	"if":     {}, "ignore": {}, "immediate": {}, "in": {}, "index": {}, "indexed": {}, "initially": {}, "inner": {}, "insert": {}, "instead": {}, "intersect": {}, "into": {}, "is": {}, "isnull": {},
	"join": {},
	"key":  {},
	"last": {}, "left": {}, "like": {}, "limit": {},
	"match": {}, "materialized": {},
	"natural": {}, "no": {}, "not": {}, "nothing": {}, "notnull": {}, "null": {}, "nulls": {},
	"of": {}, "offset": {}, "on": {}, "or": {}, "order": {}, "others": {}, "outer": {}, "over": {},
	"partition": {}, "plan": {}, "pragma": {}, "preceding": {}, "primary": {},
	"query": {},
	"raise": {}, "range": {}, "recursive": {}, "references": {}, "regexp": {}, "reindex": {}, "release": {}, "rename": {}, "replace": {}, "restrict": {}, "returning": {}, "right": {}, "rollback": {}, "row": {}, "rows": {},
	"savepoint": {}, "select": {}, "set": {},
	"table": {}, "temp": {}, "temporary": {}, "then": {}, "ties": {}, "to": {}, "transaction": {}, "trigger": {},
	"unbounded": {}, "union": {}, "unique": {}, "update": {}, "using": {},
	"vacuum": {}, "values": {}, "view": {}, "virtual": {},
	"when": {}, "where": {}, "window": {}, "with": {}, "without": {},
}

func sqliteKeyword(name string) bool {
	_, ok := sqliteKeywordSet[strings.ToLower(name)]
	return ok
}
