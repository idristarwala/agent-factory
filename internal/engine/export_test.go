package engine

import (
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// AnswerWithoutWaiting removes the pauses between tries for one test.
func AnswerWithoutWaiting(t *testing.T) {
	before := answerRetries
	answerRetries = []time.Duration{0, 0, 0}
	t.Cleanup(func() { answerRetries = before })
}

// SettledCasesForTest returns the cases an improvement would learn from.
func (f *Factory) SettledCasesForTest(domainID string) ([]LabeledCase, error) {
	cases, _, err := f.settledCases(domainID, nil)
	return cases, err
}

// HandleMemoryAndWikiTool runs a memory or wiki tool the way an agent does.
func (f *Factory) HandleMemoryAndWikiTool(c model.Case, d model.Domain, name string, args map[string]any) error {
	if _, handled, err := f.handleMemoryTool(c, d, name, args); handled {
		return err
	}
	_, _, err := f.handleWikiTool(c, d, name, args)
	return err
}

// WithFieldSources returns what a verifier is told an answer cites.
func (f *Factory) WithFieldSources(caseID string, cited []string, fields any) []string {
	return f.withFieldSources(caseID, cited, fields)
}

// StewardGrantsFor returns the tools a steward may give when this is the worker model.
func StewardGrantsFor(worker providers.Provider) []string {
	return (&Factory{Provider: worker, Roles: providers.RoleSet{Default: worker, Worker: worker}}).grantsFor(BuildSwarmInput{})
}

// ImprovementWebSearch says whether the current design of a domain would keep
// web search in an improvement, and whether the steward could grant it.
func (f *Factory) ImprovementWebSearch(domainID string) (kept, grantable bool, err error) {
	run, err := f.prepareImprove(domainID, "")
	if err != nil {
		return false, false, err
	}
	def, err := f.stewardDomain(run.in, run.current.Draft, run.answers, run.fields)
	if err != nil {
		return false, false, err
	}
	return def.WebSearch.Enabled, contains(f.grantsFor(run.in), toolWebSearch), nil
}

// AdoptedWebSearch is one adopted design: whether it grants web search, and what
// the owner has the domain set to afterwards.
type AdoptedWebSearch struct{ Grants, OwnerSets bool }

// OwnerWebSearchAfter says whether web search is on once these designs were
// adopted one after the other.
func OwnerWebSearchAfter(steps []AdoptedWebSearch) bool {
	var design swarmDesign
	var d model.Domain
	for _, step := range steps {
		draft := stewardDraftDomain{}
		if step.Grants {
			draft.Tools = []string{toolWebSearch}
		}
		design.OwnerWebSearch = design.ownerWebSearch(d)
		design.WebSearchAdopted = BuildSwarmInput{webSearch: design.OwnerWebSearch}.allowsWebSearch(draft)
		d.WebSearch.Enabled = step.OwnerSets
	}
	in := BuildSwarmInput{webSearch: design.ownerWebSearch(d)}
	return in.allowsWebSearch(stewardDraftDomain{Tools: []string{toolWebSearch}}) && in.allowsWebSearch(stewardDraftDomain{})
}
