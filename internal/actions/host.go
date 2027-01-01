package actions

import (
	"context"
	"database/sql"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

// Host is the engine surface outside actions need: records, targets, pins,
// governance gates, and outcome autonomy.
type Host interface {
	Store() *store.Store
	Clock() clock.Clock
	Save(kind, id string, obj any) error
	Event(kind string, body map[string]any)
	Refuse(op, reason string) error

	GetCase(id string) (model.Case, error)
	GetDomain(id string) (model.Domain, error)
	GetProposal(id string) (model.Proposal, error)
	GetAction(id string) (model.Action, error)
	GetPermission(id string) (model.StandingPermission, error)
	Person(id string) (model.Person, error)
	TargetFor(name string) target.Target
	SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error)
	CallContext(caseID string) context.Context
	LatestProposal(caseID string) (model.Proposal, error)
	DecisionForProposal(proposalID string) (model.Decision, error)

	PracticeDomain(d model.Domain) bool
	RefusePinOverwrite(c model.Case, d model.Domain, answer any, fields []model.FieldProposal, automated bool) error
	AssertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error
	AttachFindingToAction(d model.Domain, action *model.Action)
	RecordActionBaseline(d model.Domain, action *model.Action)
	ColdVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error
	DestructiveExecuteGate(c model.Case, d model.Domain, action model.Action, content map[string]any) error
	GateCriticForExecute(c model.Case, d model.Domain, action model.Action, content map[string]any) error
	GateOutcomeAutonomyExecute(d model.Domain, action model.Action) error
	ReserveOutcomeAutonomySlotTx(tx *sql.Tx, d model.Domain, action model.Action) error
	ExecuteShadow(action model.Action, d model.Domain, send map[string]any) (model.Receipt, error)
	AppendOutcomeAudit(entry model.OutcomeAuditEntry) error
	SpawnDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, trigger string) error
	AttributeUndoDrift(action model.Action)
}
