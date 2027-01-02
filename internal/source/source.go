package source

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
)

type Lookup struct {
	Name        string
	Status      model.EvidenceStatus
	Value       any
	Source      string
	Sensitivity model.Sensitivity
	Provenance  string
	CopiedFrom  string
	RowCount    int
	Truncated   bool
	Complete    bool
	NextCursor  string
	Warning     string
	PageSize    int
	// Untrusted marks a value from an MCP server.
	Untrusted bool
}

// Request is the case context a connector may template from.
type Request struct {
	// Context carries the trace of the case to the connector. It may be nil.
	Context  context.Context `json:"-"`
	CaseID   string
	Members  []string
	Fact     string
	Input    map[string]any
	Metadata map[string]any
}

func (r Request) context() context.Context {
	if r.Context == nil {
		return context.Background()
	}
	return r.Context
}

type Source interface {
	Lookup(caseID string, members []string, fact string) Lookup
}

// ContextualSource can bind a lookup to case input and metadata.
type ContextualSource interface {
	Source
	LookupRequest(req Request) Lookup
}

// MCPCaller invokes a read-only MCP tool for a declarative source.
type MCPCaller interface {
	CallReadOnly(ctx context.Context, server, tool string, args map[string]any) (any, error)
}

// MCPResourceReader reads a governed MCP resource snapshot.
type MCPResourceReader interface {
	ReadResource(ctx context.Context, server, uri string) (any, error)
}

// MCPPromptReader fetches a governed MCP prompt snapshot.
type MCPPromptReader interface {
	GetPrompt(ctx context.Context, server, name string, args map[string]any) (any, error)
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
	return m.LookupRequest(Request{CaseID: caseID, Members: members, Fact: fact})
}

func (m *Memory) LookupRequest(req Request) Lookup {
	if m.FailNames[req.Fact] {
		return Lookup{Name: req.Fact, Status: model.EvidenceFailed, Source: m.Name, Provenance: m.Name, Sensitivity: model.SensitivityInternal}
	}
	keys := append([]string{req.CaseID}, req.Members...)
	for _, key := range keys {
		if found, ok := m.Facts[key][req.Fact]; ok {
			return found
		}
	}
	return Lookup{Name: req.Fact, Status: model.EvidenceUnknown, Source: m.Name, Provenance: m.Name, Sensitivity: model.SensitivityInternal}
}

func lookupOrUnknown(src Source, req Request) Lookup {
	if src == nil {
		return unknownLookup(req.Fact, "unconfigured")
	}
	if ctx, ok := src.(ContextualSource); ok {
		return ctx.LookupRequest(req)
	}
	return src.Lookup(req.CaseID, req.Members, req.Fact)
}

func unknownLookup(fact, provenance string) Lookup {
	return Lookup{
		Name: fact, Status: model.EvidenceUnknown, Source: provenance, Provenance: provenance,
		Sensitivity: model.SensitivityInternal,
	}
}

func failedLookup(fact, provenance string) Lookup {
	return Lookup{
		Name: fact, Status: model.EvidenceFailed, Source: provenance, Provenance: provenance,
		Sensitivity: model.SensitivityInternal,
	}
}

func absentLookup(fact, provenance string) Lookup {
	return Lookup{
		Name: fact, Status: model.EvidenceAbsent, Source: provenance, Provenance: provenance,
		Sensitivity: model.SensitivityInternal,
	}
}

func presentLookup(fact, provenance string, value any) Lookup {
	return Lookup{
		Name: fact, Status: model.EvidencePresent, Value: value, Source: provenance, Provenance: provenance,
		Sensitivity: model.SensitivityInternal,
	}
}
