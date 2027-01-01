package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/idristarwala/agent-factory/internal/source"
)

var (
	discoveryCatalogMu sync.Mutex
	discoveryCatalogs  = map[string]*source.Catalog{}
)

func cachedDiscoveryCatalog(records []map[string]any, catalogSchema source.CatalogSchema, schema SQLSchema) (*source.Catalog, error) {
	key := discoveryCatalogKey(records, schema)
	discoveryCatalogMu.Lock()
	defer discoveryCatalogMu.Unlock()
	if loaded := discoveryCatalogs[key]; loaded != nil {
		return loaded, nil
	}
	loaded, err := source.LoadCatalog(records, catalogSchema, schema.TimeFields)
	if err != nil {
		return nil, err
	}
	discoveryCatalogs[key] = loaded
	return loaded, nil
}

func discoveryCatalogKey(records []map[string]any, schema SQLSchema) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s|%d|", schema.Identity(), len(records))
	for i, rec := range records {
		id := asString(rec["id"])
		if id == "" {
			id = fmt.Sprintf("row-%d", i+1)
		}
		sum.Write([]byte(id))
		sum.Write([]byte{0})
	}
	raw, _ := json.Marshal(schema.Catalog)
	sum.Write(raw)
	return hex.EncodeToString(sum.Sum(nil))
}

// CloseDiscoveryCatalogs releases every catalog loaded for discovery SQL.
func CloseDiscoveryCatalogs() {
	discoveryCatalogMu.Lock()
	defer discoveryCatalogMu.Unlock()
	for key, loaded := range discoveryCatalogs {
		_ = loaded.Close()
		delete(discoveryCatalogs, key)
	}
}

// DiscoveryCatalogCount is the number of catalogs currently held open.
func DiscoveryCatalogCount() int {
	discoveryCatalogMu.Lock()
	defer discoveryCatalogMu.Unlock()
	return len(discoveryCatalogs)
}
