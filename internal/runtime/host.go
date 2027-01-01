package runtime

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Runner executes work-queue claims, case advance, compaction, and loop healing
// against a Host. The engine still proposes, checks, and stores records.
type Runner struct {
	host Host
}

// New returns a runner that uses host for factory work.
func New(host Host) *Runner {
	return &Runner{host: host}
}

// Host is the factory surface runtime case execution and workers need.
type Host interface {
	Now() time.Time
	NowISO() string
	Event(kind string, payload map[string]any)
	Refuse(op, reason string) error
	Save(kind, id string, value any) error
	Get(kind, id string) (map[string]any, error)

	ClaimWork(workerID, token, now, leaseUntil string) (*model.WorkItem, error)
	CompleteWork(workID, token string, result map[string]any) (bool, error)
	FailWork(workID, token, nextAttempt string) error
	DeadLetterWork(workID, token string) error
	RenewLease(workID, token, leaseUntil string) (bool, error)
	RecoverLeases(now string) error
	LiveLeasedCases(now string) (map[string]bool, error)
	WorkFenceMatches(workID, token string) (bool, error)
	PendingDeferred(caseID string) bool
	SentActions() ([]model.Action, error)

	GetCase(id string) (model.Case, error)
	GetDomain(id string) (model.Domain, error)
	IntakeBlocksWork(kind, id string) error
	Observe(caseID string) error
	Propose(caseID string) (model.Proposal, error)
	Check(proposalID string) error
	SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error)

	RepairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage

	FallbackProvider() providers.Provider
	ChargeProvider(p providers.Provider) providers.Provider
	WorkerProvider() providers.Provider
	CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error)
	CanAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool
	CallContext(caseID string) context.Context
}
