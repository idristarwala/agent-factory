package engine

import (
	"context"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/steward"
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
	known, err := f.loadDesign(domainID)
	if err != nil {
		return false, false, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return false, false, err
	}
	design, err := f.domainCases(domainID)
	if err != nil {
		return false, false, err
	}
	in := design.Input
	in.SetWebSearch(design.OwnerChoice(d))
	in.Cases = append(append([]LabeledCase{}, design.Practice...), design.HeldOut...)
	answers, fields, err := steward.AnswerShape(in.Cases)
	if err != nil {
		return false, false, err
	}
	def, _, err := f.stewardDomain(context.Background(), in, known.Draft, answers, fields)
	if err != nil {
		return false, false, err
	}
	return def.WebSearch.Enabled, contains(f.grantsFor(in), toolWebSearch), nil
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
		design.OwnerWebSearch = design.OwnerChoice(d)
		in := BuildSwarmInput{}
		in.SetWebSearch(design.OwnerWebSearch)
		design.WebSearchAdopted = in.AllowsWebSearch(draft)
		d.WebSearch.Enabled = step.OwnerSets
	}
	in := BuildSwarmInput{}
	in.SetWebSearch(design.OwnerChoice(d))
	return in.AllowsWebSearch(stewardDraftDomain{Tools: []string{toolWebSearch}}) && in.AllowsWebSearch(stewardDraftDomain{})
}
