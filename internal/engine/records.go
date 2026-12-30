package engine

import (
	"fmt"
	"strings"
)

func (f *Factory) listKind(kind string) ([]map[string]any, error) {
	if f == nil || f.Store == nil {
		return nil, fmt.Errorf("store is missing")
	}
	return f.Store.ListWhere(kind, nil, 0, 0)
}

func (f *Factory) findDomain(kind, domainID string) ([]map[string]any, error) {
	if f == nil || f.Store == nil {
		return nil, fmt.Errorf("store is missing")
	}
	domainID = strings.TrimSpace(domainID)
	if domainID == "" {
		return f.listKind(kind)
	}
	return f.Store.Find(kind, "domain_id", domainID)
}

func (f *Factory) findField(kind, field, value string) ([]map[string]any, error) {
	if f == nil || f.Store == nil {
		return nil, fmt.Errorf("store is missing")
	}
	return f.Store.Find(kind, field, value)
}
