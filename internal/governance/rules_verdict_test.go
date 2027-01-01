package governance

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestManyDiscoveredRulesDoNotHideHarm(t *testing.T) {
	// Twenty rules tried makes helping harder to claim, never harm.
	strict := ruleAlpha / 20
	if got := RuleVerdict(0, 8, 40, strict); got != model.RuleHarmful {
		t.Fatalf("8 broken and 0 fixed is %s", got)
	}
	if got := RuleVerdict(8, 0, 40, strict); got == model.RuleHelpful {
		t.Fatal("8 fixed passes although twenty rules were tried")
	}
	if got := RuleVerdict(8, 0, 40, ruleAlpha); got != model.RuleHelpful {
		t.Fatalf("8 fixed and 0 broken is %s", got)
	}
}
