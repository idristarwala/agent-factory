package source

import "github.com/idristarwala/agent-factory/internal/model"

type Lookup struct {
	Name        string
	Status      model.EvidenceStatus
	Value       any
	Source      string
	Sensitivity model.Sensitivity
	Provenance  string
	CopiedFrom  string
}

type Source interface {
	Lookup(caseID string, members []string, fact string) Lookup
}

type Memory struct {
	Name      string
	Facts     map[string]map[string]Lookup
	FailNames map[string]bool
}

func NewMemory() *Memory {
	return &Memory{Name: "memory", Facts: map[string]map[string]Lookup{}, FailNames: map[string]bool{}}
}

func (m *Memory) Put(key string, lookup Lookup) {
	if m.Facts[key] == nil {
		m.Facts[key] = map[string]Lookup{}
	}
	if lookup.Source == "" {
		lookup.Source = m.Name
	}
	if lookup.Sensitivity == "" {
		lookup.Sensitivity = model.SensitivityInternal
	}
	if lookup.Provenance == "" {
		lookup.Provenance = m.Name
	}
	m.Facts[key][lookup.Name] = lookup
}

func (m *Memory) Lookup(caseID string, members []string, fact string) Lookup {
	if m.FailNames[fact] {
		return Lookup{Name: fact, Status: model.EvidenceFailed, Source: m.Name, Provenance: m.Name, Sensitivity: model.SensitivityInternal}
	}
	keys := append([]string{caseID}, members...)
	for _, key := range keys {
		if found, ok := m.Facts[key][fact]; ok {
			return found
		}
	}
	return Lookup{Name: fact, Status: model.EvidenceUnknown, Source: m.Name, Provenance: m.Name, Sensitivity: model.SensitivityInternal}
}
