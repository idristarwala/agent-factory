package engine

import (
	"context"
	"encoding/json"
	"fmt"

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
// The factory always supplies the tenant coordinator so every intervention is checked.
func (f *Factory) PreviewIntervention(req actions.InterventionRequest) (model.Action, model.Preview, error) {
	if req.Coordinator == nil {
		req.Coordinator = f.InterventionCoordinator()
	}
	return f.actions().PreviewIntervention(req)
}

// AuthorizeIntervention authorizes a finding-driven preview without requiring a CaseID or Decision.
func (f *Factory) AuthorizeIntervention(previewID, actorID string, hours float64, autonomousArbiter bool) (model.Authorization, error) {
	return f.actions().AuthorizeIntervention(previewID, actorID, hours, autonomousArbiter)
}

// ExecuteIntervention executes a finding-driven action through the governance gate
// (autonomous arbiter, hybrid, or human_governed), coordinator commit, and atomic
// single-use authorization boundary. The arbiter receives the InterventionContext
// saved at preview time; if override is non-empty, its FindingID must match the action.
func (f *Factory) ExecuteIntervention(ctx context.Context, actionID string, content map[string]any, override *governance.InterventionContext) (model.Receipt, error) {
	coord := f.InterventionCoordinator()
	gate := func(d model.Domain, action model.Action, send map[string]any, savedContext map[string]any, hasHumanApproval bool) error {
		var iv governance.InterventionContext
		if savedContext != nil {
			if raw, err := json.Marshal(savedContext); err == nil {
				_ = json.Unmarshal(raw, &iv)
			}
		}
		if override != nil {
			if override.FindingID == "" || override.FindingID != action.FindingID {
				return f.refuse("Execute", fmt.Sprintf("intervention context finding_id %q does not match action finding_id %q", override.FindingID, action.FindingID))
			}
			if iv.Summary == "" {
				iv.Summary = override.Summary
			}
			if len(iv.Materiality) == 0 {
				iv.Materiality = override.Materiality
			}
			if len(iv.Causal) == 0 {
				iv.Causal = override.Causal
			}
			if len(iv.Simulation) == 0 {
				iv.Simulation = override.Simulation
			}
			if len(iv.Evidence) == 0 {
				iv.Evidence = override.Evidence
			}
		}
		if iv.FindingID == "" || iv.FindingID != action.FindingID {
			return f.refuse("Execute", "saved intervention context does not match action finding_id")
		}
		return f.gov().GateIntervention(ctx, d, iv, action.Target, send, &action, hasHumanApproval)
	}
	return f.actions().ExecuteIntervention(actionID, content, coord, gate)
}

// UndoIntervention reverses a confirmed finding-driven delivery and releases its
// committed coordinator claim.
func (f *Factory) UndoIntervention(actionID, actorID, reason string) (model.Action, error) {
	undone, err := f.UndoDelivery(actionID, actorID, reason)
	if err != nil {
		return undone, err
	}
	_ = f.actions().ReleaseInterventionProposal(actionID, f.InterventionCoordinator())
	return undone, nil
}
