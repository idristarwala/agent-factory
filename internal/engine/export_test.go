package engine

import (
	"testing"
	"time"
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
