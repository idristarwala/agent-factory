package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/source"
)

func loadDiscoveryCatalog(loop *Loop, records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, bool, error) {
	if loop == nil {
		loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
		return loaded, true, err
	}
	loaded, err := loop.cachedDiscoveryCatalog(records, catalogSchema, schema)
	return loaded, false, err
}

func (l *Loop) cachedDiscoveryCatalog(records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, error) {
	if l == nil {
		return source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	}
	key := discoveryCatalogKey(records, schema)
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	if l.catalogs == nil {
		l.catalogs = map[string]*source.Catalog{}
	}
	if loaded := l.catalogs[key]; loaded != nil {
		return loaded, nil
	}
	loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	if err != nil {
		return nil, err
	}
	l.catalogs[key] = loaded
	return loaded, nil
}

func discoveryCatalogKey(records []map[string]any, schema SQLSchema) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s|%d|", schema.Identity(), len(records))
	raw, _ := json.Marshal(records)
	sum.Write(raw)
	meta, _ := json.Marshal(schema.Catalog)
	sum.Write(meta)
	return hex.EncodeToString(sum.Sum(nil))
}

// CloseCatalogs releases catalogs loaded for this loop.
func (l *Loop) CloseCatalogs() {
	if l == nil {
		return
	}
	l.catalogMu.Lock()
	defer l.catalogMu.Unlock()
	for key, loaded := range l.catalogs {
		_ = loaded.Close()
		delete(l.catalogs, key)
	}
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
