package actions

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestActionMatchesDecisionAndEmptyStamp(t *testing.T) {
	d := model.Domain{AllowedAnswers: []string{"complete", "incomplete"}}
	if !actionMatchesDecision(map[string]any{"mark": "complete"}, "complete", d) {
		t.Fatal("matching answer should be accepted")
	}
	if actionMatchesDecision(map[string]any{"mark": "incomplete"}, "complete", d) {
		t.Fatal("a different allowed answer must not match")
	}
	if parseTime("").IsZero() != true {
		t.Fatal("empty stamp should parse as zero")
	}
}
