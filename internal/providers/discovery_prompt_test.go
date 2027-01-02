package providers

import (
	"strings"
	"testing"
)

func TestDiscoveryPromptDoesNotAskForACaseDecision(t *testing.T) {
	for _, purpose := range []string{"discovery_specialist", "discovery_critic", "discovery_debate_critic", "discovery_debate_falsifier", "discovery_debate_verdict", "discovery_debate_arbiter"} {
		if got := buildPrompt(Request{Purpose: purpose, Instructions: "Search."}); strings.Contains(got, "cannot_answer") || strings.Contains(got, "cited_evidence") {
			t.Fatalf("%s got the case format: %s", purpose, got)
		}
	}
	if got := buildPrompt(Request{Purpose: "propose"}); !strings.Contains(got, "answer cannot_answer") {
		t.Fatal("case decisions must keep the abstention rule")
	}
}
