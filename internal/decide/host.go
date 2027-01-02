package decide

import (
	"database/sql"
	"math/rand"
	"sync"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/observe"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Host is the engine surface check, decide, review, pins, and done need.
type Host interface {
	Store() *store.Store
	Clock() clock.Clock
	RNG() *rand.Rand
	Checker() map[string]map[string]int
	Mu() *sync.RWMutex

	Save(kind, id string, obj any) error
	SaveCase(c model.Case) error
	Event(kind string, body map[string]any)
	Refuse(op, reason string) error
	GetCase(id string) (model.Case, error)
	GetCaseTx(tx *sql.Tx, id string) (model.Case, error)
	GetDomain(id string) (model.Domain, error)
	GetConfig(id string) (model.Configuration, error)
	GetProposal(id string) (model.Proposal, error)
	GetProposalTx(tx *sql.Tx, id string) (model.Proposal, error)
	GetPermission(id string) (model.StandingPermission, error)
	Person(id string) (model.Person, error)
	ListKind(kind string) ([]map[string]any, error)
	LoadedDomain(id string) LoadedDomain
	RuntimeDomain(d model.Domain) (model.Domain, error)
	SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error)
	PreserveSettledCase(c model.Case) model.Case
	SnapshotFacts(snapshotID string) ([]model.Evidence, error)
	MissingCited(caseID string, cited []string, known map[string]bool) []string
	CheckCaseCitations(prop model.Proposal, d model.Domain) (model.CheckFinding, string)
	ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any)
	Propose(caseID, configurationID string) (model.Proposal, error)
	Observe(caseID string, names []string) (model.Snapshot, error)
	ObserveRecords(caseID string, records []InlineEvidence) (model.Snapshot, error)
	AdmitCase(in AdmitOptions) (model.Case, error)
	MatchingPermission(d model.Domain, c model.Case, action string) *model.StandingPermission
	AssertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error
	TraceDecision(caseID string, commit func() (model.Decision, error)) (model.Decision, error)
	ArbiterReady(d model.Domain) bool
	ArbitrateAnswer(c model.Case, d model.Domain, prop model.Proposal) (model.ArbiterReceipt, error)
	ColdVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error
	RecordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any)
	AttributeMemoryOutcomes(c model.Case, d model.Domain, dec model.Decision, prop model.Proposal)
	SyncSettledMemory(d model.Domain) error
	AttributeDecisionDrift(prop model.Proposal, dec model.Decision)
	RecordShadowProposalTx(tx *sql.Tx, d model.Domain, c model.Case, prop model.Proposal, dec model.Decision) error
	SpawnDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, trigger string) error
	ProposalSetOwnershipConflict(proposalIDs []string) error
	Explain(subjectID string) map[string]any
	EgressPolicy() egress.Policy
}

// LoadedDomain is the runtime view of a loaded pack the checks may call.
type LoadedDomain struct {
	ID    string
	Hooks []func(payload map[string]any) (map[string]any, error)
}

// InlineEvidence is one named fact attached to a case.
type InlineEvidence = observe.InlineEvidence

// AdmitOptions opens a case.
type AdmitOptions = observe.AdmitOptions
