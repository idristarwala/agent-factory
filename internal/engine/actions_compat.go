package engine

import (
	"context"
	"database/sql"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

type factoryActionsHost struct{ f *Factory }

func (h factoryActionsHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryActionsHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryActionsHost) Save(kind, id string, obj any) error { return h.f.save(kind, id, obj) }
func (h factoryActionsHost) Event(kind string, body map[string]any) {
	h.f.event(kind, body)
}
func (h factoryActionsHost) Refuse(op, reason string) error { return h.f.refuse(op, reason) }
func (h factoryActionsHost) GetCase(id string) (model.Case, error) {
	return h.f.getCase(id)
}
func (h factoryActionsHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}
func (h factoryActionsHost) GetProposal(id string) (model.Proposal, error) {
	return h.f.getProposal(id)
}
func (h factoryActionsHost) GetAction(id string) (model.Action, error) {
	return h.f.getAction(id)
}
func (h factoryActionsHost) GetPermission(id string) (model.StandingPermission, error) {
	return h.f.getPermission(id)
}
func (h factoryActionsHost) Person(id string) (model.Person, error) { return h.f.person(id) }
func (h factoryActionsHost) TargetFor(name string) target.Target    { return h.f.targetFor(name) }
func (h factoryActionsHost) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	return h.f.setCondition(c, cond, reason)
}
func (h factoryActionsHost) CallContext(caseID string) context.Context {
	ctx := h.f.callContext(caseID)
	if h.f != nil && h.f.Store != nil {
		ctx = store.WithTenant(ctx, h.f.Store.CurrentTenant())
	}
	return ctx
}
func (h factoryActionsHost) LatestProposal(caseID string) (model.Proposal, error) {
	return h.f.latestProposal(caseID)
}
func (h factoryActionsHost) DecisionForProposal(proposalID string) (model.Decision, error) {
	return h.f.decisionForProposal(proposalID)
}
func (h factoryActionsHost) PracticeDomain(d model.Domain) bool { return h.f.practiceDomain(d) }
func (h factoryActionsHost) RefusePinOverwrite(c model.Case, d model.Domain, answer any, fields []model.FieldProposal, automated bool) error {
	return h.f.refusePinOverwrite(c, d, answer, fields, automated)
}
func (h factoryActionsHost) AssertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error {
	return h.f.assertPermission(perm, d, c, action, amount)
}
func (h factoryActionsHost) AttachFindingToAction(d model.Domain, action *model.Action) {
	h.f.attachFindingToAction(d, action)
}
func (h factoryActionsHost) RecordActionBaseline(d model.Domain, action *model.Action) {
	h.f.recordActionBaseline(d, action)
}
func (h factoryActionsHost) ColdVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error {
	return h.f.coldVerifierBlocksAction(d, prop, standing)
}
func (h factoryActionsHost) DestructiveExecuteGate(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	return h.f.destructiveExecuteGate(c, d, action, content)
}
func (h factoryActionsHost) GateCriticForExecute(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	return h.f.gateCriticForExecute(c, d, action, content)
}
func (h factoryActionsHost) GateOutcomeAutonomyExecute(d model.Domain, action model.Action) error {
	return h.f.gateOutcomeAutonomyExecute(d, action)
}
func (h factoryActionsHost) ReserveOutcomeAutonomySlotTx(tx *sql.Tx, d model.Domain, action model.Action) error {
	return h.f.reserveOutcomeAutonomySlotTx(tx, d, action)
}
func (h factoryActionsHost) ExecuteShadow(action model.Action, d model.Domain, send map[string]any) (model.Receipt, error) {
	return h.f.executeShadow(action, d, send)
}
func (h factoryActionsHost) AppendOutcomeAudit(entry model.OutcomeAuditEntry) error {
	return h.f.appendOutcomeAudit(entry)
}
func (h factoryActionsHost) SpawnDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, trigger string) error {
	return h.f.spawnDownstream(c, d, prop, dec, trigger)
}
func (h factoryActionsHost) AttributeUndoDrift(action model.Action) {
	h.f.attributeUndoDrift(action)
}

// actions builds the service from the calling factory so a WithTenant copy
// uses that tenant's store. Actions keep no process-wide runner.
func (f *Factory) actions() *actions.Service {
	return actions.New(factoryActionsHost{f: f})
}

func (f *Factory) Preview(caseID, targetName string, content, reliedOn map[string]any, rev model.Reversibility, lessonIDs []string, undoOf string) (model.Action, model.Preview, error) {
	return f.actions().Preview(caseID, targetName, content, reliedOn, rev, lessonIDs, undoOf)
}
func (f *Factory) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	return f.actions().Authorize(previewID, actorID, hours, standingID, secondActor)
}
func (f *Factory) Cosign(authID, actorID string) (model.Authorization, error) {
	return f.actions().Cosign(authID, actorID)
}
func (f *Factory) Execute(actionID string, content map[string]any) (model.Receipt, error) {
	return f.actions().Execute(actionID, content)
}
func (f *Factory) SettleAs(actorID, actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	return f.actions().SettleAs(actorID, actionID, personOutcome)
}
func (f *Factory) Settle(actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	return f.actions().Settle(actionID, personOutcome)
}
func (f *Factory) LateProof(actionID string, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	return f.actions().LateProof(actionID, outcome, proof)
}
func (f *Factory) WithdrawAction(actionID string) map[string]any {
	return f.actions().WithdrawAction(actionID)
}
func (f *Factory) VerifyDelivery(actionID string) (model.Action, error) {
	return f.actions().VerifyDelivery(actionID)
}
func (f *Factory) UndoDelivery(actionID, actorID, reason string) (model.Action, error) {
	return f.actions().UndoDelivery(actionID, actorID, reason)
}
func (f *Factory) reverseDelivery(actionID, actorID, reason string) (model.Action, error) {
	return f.actions().ReverseDelivery(actionID, actorID, reason)
}
