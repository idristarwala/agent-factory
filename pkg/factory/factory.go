// Package factory is the public process API. Integrators open a factory and
// register custom action targets without importing internal packages.
package factory

import (
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/pkg/source"
	"github.com/idristarwala/agent-factory/pkg/target"
)

// Factory wraps the engine so custom binaries can register action targets.
type Factory struct {
	inner *engine.Factory
}

// Open opens SQLite or PostgreSQL storage and binds the selected provider.
func Open(dsn string) (*Factory, error) {
	inner, err := engine.Open(dsn, providers.SelectFromEnv(), clock.Real{})
	if err != nil {
		return nil, err
	}
	return &Factory{inner: inner}, nil
}

// Close releases storage and target sessions owned by the engine.
func (f *Factory) Close() error {
	if f == nil || f.inner == nil {
		return nil
	}
	return f.inner.Close()
}

// RegisterSource connects an evidence source for one domain.
func (f *Factory) RegisterSource(domainID string, src source.Source) {
	f.inner.RegisterSource(domainID, src)
}

// RegisterTarget connects an action target by name.
func (f *Factory) RegisterTarget(name string, t target.Target) {
	f.inner.RegisterTarget(name, t)
}

// UnregisterTarget removes a previously registered action target.
func (f *Factory) UnregisterTarget(name string) {
	f.inner.UnregisterTarget(name)
}

// ListTargetNames returns the registered action target names.
func (f *Factory) ListTargetNames() []string {
	return f.inner.ListTargetNames()
}

// RegisterConfiguredTargets opens HTTP, webhook, and MCP targets from specs.
func (f *Factory) RegisterConfiguredTargets(specs []target.Spec) error {
	return target.RegisterWith(specs, f.inner.TargetOptions(), f.RegisterTarget)
}
