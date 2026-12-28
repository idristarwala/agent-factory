// Package source is the public evidence-source API. Integrators implement Source
// and register it through pkg/factory without importing internal packages.
package source

import intern "github.com/idristarwala/agent-factory/internal/source"

type (
	// Source looks up one named fact for a case.
	Source = intern.Source
	// ContextualSource can template a lookup from case input and metadata.
	ContextualSource = intern.ContextualSource
	// Lookup is one four-state evidence observation.
	Lookup = intern.Lookup
	// Request is the case context a connector may read.
	Request = intern.Request
	// Memory is the in-memory source used by tests and the offline demo.
	Memory = intern.Memory
	// Spec is one declarative evidence connector.
	Spec = intern.Spec
	// Declarative binds named facts to HTTP, GraphQL, SQL, or MCP connectors.
	Declarative = intern.Declarative
	// MCPCaller invokes a read-only MCP tool.
	MCPCaller = intern.MCPCaller
	// MCPResourceReader reads a governed MCP resource snapshot.
	MCPResourceReader = intern.MCPResourceReader
	// MCPPromptReader fetches a governed MCP prompt snapshot.
	MCPPromptReader = intern.MCPPromptReader
)

// NewMemory returns an in-memory source.
func NewMemory() *Memory { return intern.NewMemory() }

// NewDeclarative builds connectors from parsed specs.
func NewDeclarative(specs []Spec) *Declarative { return intern.NewDeclarative(specs) }

// ParseSpec validates one domain sources: entry.
func ParseSpec(raw map[string]any) (Spec, error) { return intern.ParseSpec(raw) }

// ParseAll validates a domain sources: list.
func ParseAll(raw []map[string]any) ([]Spec, error) { return intern.ParseAll(raw) }
