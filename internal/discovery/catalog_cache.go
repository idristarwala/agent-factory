package discovery

import (
	"github.com/idristarwala/agent-factory/internal/source"
)

type cachedDiscoveryCatalog struct {
	records []map[string]any
	loaded  *source.Catalog
}

func loadDiscoveryCatalog(loop *Loop, key, records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, bool, error) {
	if loop == nil {
		loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
		return loaded, true, err
	}
	loaded, err := loop.cachedDiscoveryCatalog(key, records, catalogSchema, schema)
	return loaded, false, err
}

func (l *Loop) lookupDiscoveryCatalog(records []map[string]any) *source.Catalog {
	if l == nil {
		return nil
	}
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for _, entry := range l.catalogs {
		if sameRecordSlice(entry.records, records) {
			return entry.loaded
		}
	}
	return nil
}

func (l *Loop) cachedDiscoveryCatalog(key, records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, error) {
	if l == nil {
		return source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	}
	if loaded := l.lookupDiscoveryCatalog(key); loaded != nil {
		return loaded, nil
	}
	loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	if err != nil {
		return nil, err
	}
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for _, entry := range l.catalogs {
		if sameRecordSlice(entry.records, key) {
			_ = loaded.Close()
			return entry.loaded, nil
		}
	}
	l.catalogs = append(l.catalogs, cachedDiscoveryCatalog{records: key, loaded: loaded})
	return loaded, nil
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
