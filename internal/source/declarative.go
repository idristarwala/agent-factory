package source

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
)

// Declarative binds named facts to HTTP, GraphQL, SQL, or MCP connectors.
type Declarative struct {
	Specs    map[string]Spec
	Fallback Source
	HTTP     *http.Client
	Policy   egress.Policy
	MCP      MCPCaller
	cache    *ttlCache
	mu       sync.Mutex
	dbs      map[string]*sql.DB
}

func NewDeclarative(specs []Spec) *Declarative {
	out := &Declarative{Specs: map[string]Spec{}, cache: newTTLCache(), dbs: map[string]*sql.DB{}}
	for _, spec := range specs {
		out.Specs[spec.Name] = spec
	}
	return out
}

func NewDeclarativeFromRaw(raw []map[string]any) (*Declarative, error) {
	specs, err := ParseAll(raw)
	if err != nil {
		return nil, err
	}
	return NewDeclarative(specs), nil
}

func (d *Declarative) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var first error
	for name, db := range d.dbs {
		if err := db.Close(); err != nil && first == nil {
			first = err
		}
		delete(d.dbs, name)
	}
	return first
}

// OpenConnections is how many database connections the source holds open.
func (d *Declarative) OpenConnections() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.dbs)
}

func (d *Declarative) Lookup(caseID string, members []string, fact string) Lookup {
	return d.LookupRequest(Request{CaseID: caseID, Members: members, Fact: fact})
}

func (d *Declarative) LookupRequest(req Request) Lookup {
	if d == nil {
		return unknownLookup(req.Fact, "unconfigured")
	}
	spec, ok := d.Specs[req.Fact]
	if !ok || !spec.Connector() {
		if d.Fallback != nil {
			return lookupOrUnknown(d.Fallback, req)
		}
		return unknownLookup(req.Fact, "unconfigured")
	}
	key := cacheKey(spec, req)
	if cached, hit := d.cache.get(key); hit {
		return cached
	}
	var lookup Lookup
	switch spec.Kind {
	case KindHTTP, KindGraphQL:
		lookup = d.lookupHTTP(spec, req)
	case KindSQL:
		lookup = d.lookupSQL(spec, req)
	case KindMCP:
		lookup = d.lookupMCP(spec, req)
	case KindMCPResource:
		lookup = d.lookupMCPResource(spec, req)
	case KindMCPPrompt:
		lookup = d.lookupMCPPrompt(spec, req)
	default:
		lookup = unknownLookup(req.Fact, "unconfigured")
	}
	if spec.TTLSeconds > 0 && lookup.Status != model.EvidenceFailed {
		d.cache.put(key, lookup, time.Duration(spec.TTLSeconds*float64(time.Second)))
	}
	return lookup
}

func (d *Declarative) lookupSQL(spec Spec, req Request) Lookup {
	provenance := "evidence_source:" + spec.Name
	if !AllowedDSNEnv(spec.DSNEnv) {
		return failedLookup(spec.Name, provenance)
	}
	dsn := strings.TrimSpace(os.Getenv(spec.DSNEnv))
	if dsn == "" {
		return unknownLookup(spec.Name, provenance)
	}
	if sqlDriver(dsn) == "pgx" {
		if err := ReadOnlySQLPostgres(spec.Query); err != nil {
			return failedLookup(spec.Name, provenance)
		}
	} else if err := ReadOnlySQL(spec.Query); err != nil {
		return failedLookup(spec.Name, provenance)
	}
	db, err := d.db(spec.DSNEnv, dsn)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	args := make([]any, 0, len(spec.Args))
	for _, arg := range spec.Args {
		args = append(args, Render(arg, req))
	}
	timeout := 15 * time.Second
	if spec.TimeoutSeconds > 0 {
		timeout = time.Duration(spec.TimeoutSeconds * float64(time.Second))
	}
	page, err := QuerySQL(context.Background(), db, spec.Query, args, SQLReadOptions{
		Timeout: timeout, PageSize: spec.PageSize, MaxRows: spec.MaxRows, MaxBytes: spec.MaxBytes,
		Cursor: spec.Cursor, CursorKeys: spec.CursorKeys, OrderBy: spec.OrderBy, Paginate: spec.Cursor != "",
		Dialect: sqlDriver(dsn),
	})
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	rows := page.Rows
	if len(rows) == 0 {
		lookup := absentLookup(spec.Name, provenance)
		lookup.Complete = page.Meta.Complete
		lookup.RowCount = 0
		return lookup
	}
	var value any
	if len(rows) == 1 {
		row := rows[0]
		value = row
		if spec.JSONPath != "" {
			extracted, ok := ExtractJSONPath(row, spec.JSONPath)
			if !ok {
				return failedLookup(spec.Name, provenance)
			}
			value = extracted
		} else if len(row) == 1 {
			for _, v := range row {
				value = v
			}
		}
	} else {
		value = rows
		if spec.JSONPath != "" {
			extracted, ok := ExtractJSONPath(rows, spec.JSONPath)
			if !ok {
				return failedLookup(spec.Name, provenance)
			}
			value = extracted
		}
	}
	if value == nil {
		return absentLookup(spec.Name, provenance)
	}
	if !matchesSchema(value, spec.Schema) {
		return failedLookup(spec.Name, provenance)
	}
	lookup := presentLookup(spec.Name, provenance, value)
	lookup.RowCount = page.Meta.RowCount
	lookup.Truncated = page.Meta.Truncated
	lookup.Complete = page.Meta.Complete
	lookup.NextCursor = page.Meta.NextCursor
	lookup.Warning = page.Meta.Warning
	lookup.PageSize = page.Meta.PageSize
	return lookup
}

func (d *Declarative) lookupMCP(spec Spec, req Request) Lookup {
	provenance := "evidence_source:" + spec.Name
	if d.MCP == nil {
		return unknownLookup(spec.Name, provenance)
	}
	args := RenderMap(spec.Arguments, req)
	if args == nil {
		args = map[string]any{}
	}
	raw, err := d.MCP.CallReadOnly(spec.Server, spec.Tool, args)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	if raw == nil {
		return absentLookup(spec.Name, provenance)
	}
	value := raw
	if spec.JSONPath != "" {
		extracted, ok := ExtractJSONPath(raw, spec.JSONPath)
		if !ok {
			if text, ok := raw.(string); ok {
				extracted, ok = extractFromJSONText(text, spec.JSONPath)
			}
			if !ok {
				return failedLookup(spec.Name, provenance)
			}
		}
		value = extracted
	}
	if value == nil {
		return absentLookup(spec.Name, provenance)
	}
	if !matchesSchema(value, spec.Schema) {
		return failedLookup(spec.Name, provenance)
	}
	return presentLookup(spec.Name, provenance, value)
}

func (d *Declarative) lookupMCPResource(spec Spec, req Request) Lookup {
	provenance := "evidence_source:" + spec.Name
	reader, ok := d.MCP.(MCPResourceReader)
	if !ok || reader == nil {
		return unknownLookup(spec.Name, provenance)
	}
	uri := Render(spec.URI, req)
	raw, err := reader.ReadResource(spec.Server, uri)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	return mcpSnapshotLookup(spec, provenance, raw)
}

func (d *Declarative) lookupMCPPrompt(spec Spec, req Request) Lookup {
	provenance := "evidence_source:" + spec.Name
	reader, ok := d.MCP.(MCPPromptReader)
	if !ok || reader == nil {
		return unknownLookup(spec.Name, provenance)
	}
	args := RenderMap(spec.Arguments, req)
	if args == nil {
		args = map[string]any{}
	}
	raw, err := reader.GetPrompt(spec.Server, spec.Prompt, args)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	return mcpSnapshotLookup(spec, provenance, raw)
}

func mcpSnapshotLookup(spec Spec, provenance string, raw any) Lookup {
	if raw == nil {
		return absentLookup(spec.Name, provenance)
	}
	value := raw
	if spec.JSONPath != "" {
		extracted, ok := ExtractJSONPath(raw, spec.JSONPath)
		if !ok {
			if text, ok := raw.(string); ok {
				extracted, ok = extractFromJSONText(text, spec.JSONPath)
			}
			if !ok {
				return failedLookup(spec.Name, provenance)
			}
		}
		value = extracted
	}
	if value == nil {
		return absentLookup(spec.Name, provenance)
	}
	if !matchesSchema(value, spec.Schema) {
		return failedLookup(spec.Name, provenance)
	}
	return presentLookup(spec.Name, provenance, value)
}

func (d *Declarative) db(envName, dsn string) (*sql.DB, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if db := d.dbs[envName]; db != nil {
		return db, nil
	}
	driver := sqlDriver(dsn)
	openDSN := dsn
	if driver == "sqlite" && !strings.Contains(dsn, "query_only") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		openDSN = dsn + sep + "_pragma=query_only(1)"
	}
	db, err := sql.Open(driver, openDSN)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	d.dbs[envName] = db
	return db, nil
}

func extractFromJSONText(text, path string) (any, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	var doc any
	if err := jsonUnmarshal([]byte(text), &doc); err != nil {
		return nil, false
	}
	return ExtractJSONPath(doc, path)
}

func HasConnector(specs map[string]Spec, fact string) bool {
	spec, ok := specs[fact]
	return ok && spec.Connector()
}

func Describe(spec Spec) string {
	if !spec.Connector() {
		return spec.Name
	}
	return fmt.Sprintf("%s:%s", spec.Kind, spec.Name)
}
