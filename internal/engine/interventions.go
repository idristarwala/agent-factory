package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
)

// InterventionCoordinator returns a tenant-scoped multi-intervention conflict,
// resource-pool, and experiment-isolation coordinator backed by the factory store.
func (f *Factory) InterventionCoordinator() *actions.Coordinator {
	return &actions.Coordinator{
		Store: f.Store,
		Clock: f.Clock,
	}
}

// PreviewIntervention previews a finding-driven action without requiring a CaseID or Decision.
func (f *Factory) PreviewIntervention(req actions.InterventionRequest) (model.Action, model.Preview, error) {
	return f.actions().PreviewIntervention(req)
}

// AuthorizeIntervention authorizes a finding-driven preview without requiring a CaseID or Decision.
func (f *Factory) AuthorizeIntervention(previewID, actorID string, hours float64, autonomousArbiter bool) (model.Authorization, error) {
	return f.actions().AuthorizeIntervention(previewID, actorID, hours, autonomousArbiter)
}

// ExecuteIntervention executes a finding-driven action through the governance gate
// (autonomous arbiter, hybrid, or human_governed) and atomic single-use authorization boundary.
func (f *Factory) ExecuteIntervention(ctx context.Context, actionID string, content map[string]any, iv governance.InterventionContext) (model.Receipt, error) {
	gate := func(d model.Domain, action model.Action, send map[string]any, hasHumanApproval bool) error {
		return f.gov().GateIntervention(ctx, d, iv, action.Target, send, &action, hasHumanApproval)
	}
	return f.actions().ExecuteIntervention(actionID, content, gate)
}
