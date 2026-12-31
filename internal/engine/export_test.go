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
