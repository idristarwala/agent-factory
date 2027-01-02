package observe

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Host is the engine surface admit, observe, intake, and triage need.
type Host interface {
	Store() *store.Store
	Clock() clock.Clock
	Provider() providers.Provider
	Save(kind, id string, obj any) error
	SaveCase(c model.Case) error
	Event(kind string, body map[string]any)
	Refuse(op, reason string) error
	GetCase(id string) (model.Case, error)
	GetDomain(id string) (model.Domain, error)
	GetInvestigation(id string) (model.InvestigationRun, error)
	SourceFor(domainID string) source.Source
	CallContext(caseID string) context.Context
	LookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup
	FilterEvidenceAsOf(ctx context.Context, facts []model.Evidence) []model.Evidence
	EvidenceProvenance(ids []string) []map[string]any
	EgressPolicy() egress.Policy
	AttachAdmitCriteria(c *model.Case, d model.Domain, requested *model.DoneCriteria) error
	PreserveSettledCase(c model.Case) model.Case
	GateCaseCompletion(c model.Case) (model.Case, bool, error)
	BeginHumanReview(c model.Case) model.Case
	ResumeInvestigation(run model.InvestigationRun)
}
