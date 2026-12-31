package engine

import (
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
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
