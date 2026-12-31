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
