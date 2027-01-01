package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestEscalationDefaultsAndConflicts(t *testing.T) {
	cfg := NormalizeEscalation(model.EscalationConfig{TargetModel: "frontier"})
	if !cfg.Enabled || cfg.MaxEscalations != 1 || !TriggerEnabled(cfg, "low_confidence") {
		t.Fatalf("cfg=%#v", cfg)
	}
	if ToolErrorCount([]model.ToolTrace{{IsError: true}, {IsError: false}}) != 1 {
		t.Fatal("tool error count")
	}
	if !ConflictingEvidence([]model.Evidence{
		{Name: "qty", Status: model.EvidencePresent, Value: 1},
		{Name: "qty", Status: model.EvidencePresent, Value: 2},
	}) {
		t.Fatal("expected conflicting evidence")
	}
	if !ConflictingSpecialists([]model.SpecialistRun{
		{Status: "completed", Answer: "a"},
		{Status: "completed", Answer: "b"},
	}) {
		t.Fatal("expected conflicting specialists")
	}
}
