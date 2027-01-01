package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestCitationHelpersAndTruncationPrompt(t *testing.T) {
	known := KnownEvidenceIDs([]model.Evidence{{ID: "ev_1"}, {ID: "ev_2"}})
	missing := MissingCitations([]string{"ev_1", "ev_9", "ev_9"}, known)
	if len(missing) != 1 || missing[0] != "ev_9" {
		t.Fatalf("missing=%v", missing)
	}
	prompt := CitationRepairPrompt(missing, known)
	if prompt == "" || TruncationRecoveryPrompt() == "" {
		t.Fatal("expected repair prompts")
	}
	resp := providers.Response{FinishReason: "length"}
	if TruncatedAnswer(resp) != providers.TruncatedAnswer(resp) {
		t.Fatal("truncation helper drifted from providers")
	}
}
