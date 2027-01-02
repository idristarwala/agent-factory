package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const tenantMapSep = "\x1f"

func tenantMapKey(tenant, id string) string {
	if tenant == "" {
		return id
	}
	return tenant + tenantMapSep + id
}

func splitTenantMapKey(key string) (tenant, id string) {
	tenant, id, ok := strings.Cut(key, tenantMapSep)
	if !ok {
		return "", key
	}
	return tenant, id
}

func (f *Factory) currentTenant() string {
	if f == nil || f.Store == nil {
		return ""
	}
	return f.Store.CurrentTenant()
}

func (f *Factory) mapKey(id string) string {
	return tenantMapKey(f.currentTenant(), id)
}

func (f *Factory) ownsMapKey(key string) bool {
	tenant, _ := splitTenantMapKey(key)
	return tenant == f.currentTenant()
}

func (f *Factory) peopleSnapshot() map[string]model.Person {
	out := map[string]model.Person{}
	if f == nil {
		return out
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	for key, person := range f.People {
		if !f.ownsMapKey(key) {
			continue
		}
		_, id := splitTenantMapKey(key)
		out[id] = person
	}
	return out
}
