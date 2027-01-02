package discovery

import (
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/source"
)

type cachedDiscoveryCatalog struct {
	records   []map[string]any
	schemaKey string
	loaded    *source.Catalog
}

func loadDiscoveryCatalog(loop *Loop, key, records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, bool, error) {
	if loop == nil {
		loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
		return loaded, true, err
	}
	loaded, err := loop.cachedDiscoveryCatalog(key, records, catalogSchema, schema)
	return loaded, false, err
}

func (l *Loop) lookupDiscoveryCatalog(records []map[string]any, schema SQLSchema) *source.Catalog {
	if l == nil {
		return nil
	}
	want := discoveryCatalogSchemaKey(schema)
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for _, entry := range l.catalogs {
		if sameRecordSlice(entry.records, records) && entry.schemaKey == want {
			return entry.loaded
		}
	}
	return nil
}

func (l *Loop) cachedDiscoveryCatalog(key, records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, error) {
	if l == nil {
		return source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	}
	if loaded := l.lookupDiscoveryCatalog(key, schema); loaded != nil {
		return loaded, nil
	}
	loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	if err != nil {
		return nil, err
	}
	schemaKey := discoveryCatalogSchemaKey(schema)
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for _, entry := range l.catalogs {
		if sameRecordSlice(entry.records, key) && entry.schemaKey == schemaKey {
			_ = loaded.Close()
			return entry.loaded, nil
		}
	}
	l.catalogs = append(l.catalogs, cachedDiscoveryCatalog{records: key, schemaKey: schemaKey, loaded: loaded})
	return loaded, nil
}

func discoveryCatalogSchemaKey(schema SQLSchema) string {
	if discoverySchemaEmpty(schema) {
		return ""
	}
	return schema.Identity() + "|" + catalogTypeKey(schema.Catalog) + "|" + strings.Join(schema.TimeFields, ",")
}

func discoverySchemaEmpty(schema SQLSchema) bool {
	return len(schema.Names) == 0 && len(schema.Sources) == 0 && len(schema.Aliases) == 0 && len(schema.Catalog.Tables) == 0 && len(schema.TimeFields) == 0
}

func catalogTypeKey(schema source.CatalogSchema) string {
	parts := make([]string, 0, len(schema.Tables))
	for _, table := range schema.Tables {
		cols := make([]string, 0, len(table.Columns))
		for _, col := range table.Columns {
			cols = append(cols, col.Name+":"+col.Type)
		}
		sort.Strings(cols)
		parts = append(parts, table.Name+"{"+strings.Join(cols, ",")+"}")
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func sameRecordSlice(a, b []map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

// CloseCatalogs releases catalogs loaded for this loop.
func (l *Loop) CloseCatalogs() {
	if l == nil {
		return
	}
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for _, entry := range l.catalogs {
		_ = entry.loaded.Close()
	}
	l.catalogs = nil
}

// CatalogCount is the number of catalogs this loop currently holds.
func (l *Loop) CatalogCount() int {
	if l == nil {
		return 0
	}
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	return len(l.catalogs)
}
