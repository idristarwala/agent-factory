package engine

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func sized(size int, answer string) LabeledCase {
	return withEvidence(LabeledCase{ID: fmt.Sprintf("c%d", size), Input: map[string]any{"size": size}, Expected: answer})
}

func TestCaseInputKeepsEvidenceStatesApart(t *testing.T) {
	seen := map[string]model.EvidenceStatus{}
	for _, status := range []model.EvidenceStatus{model.EvidencePresent, model.EvidenceAbsent, model.EvidenceUnknown, model.EvidenceFailed} {
		key := inputKey(LabeledCase{Evidence: []InlineEvidence{{Name: "x", Status: status}}})
		if other, ok := seen[key]; ok {
			t.Fatalf("%s reads the same as %s", status, other)
		}
		seen[key] = status
	}
	if got := caseInput(sized(5, "small")); fmt.Sprint(got) != "map[size:5]" {
		t.Fatalf("present evidence reads %v", got)
	}
}

func TestExtendSplitKeepsSidesAndGrowsBoth(t *testing.T) {
	var first []LabeledCase
	for size := 0; size < 30; size++ {
		first = append(first, sized(size, []string{"small", "big"}[size%2]))
	}
	practice, heldOut := splitPastCases(first)
	if len(practice) != 20 || len(heldOut) != 10 {
		t.Fatalf("split %d and %d", len(practice), len(heldOut))
	}
	if p, h := extendSplit(practice, heldOut, []LabeledCase{heldOut[0], practice[0]}); len(p) != 21 || len(h) != 11 {
		t.Fatalf("a repeated input changed sides: %d and %d", len(p), len(h))
	}
	// Settled cases arrive one at a time.
	for size := 30; size < 60; size++ {
		practice, heldOut = extendSplit(practice, heldOut, []LabeledCase{sized(size, "big")})
	}
	if len(practice) != 40 || len(heldOut) != 20 {
		t.Fatalf("after 30 more cases the split is %d and %d", len(practice), len(heldOut))
	}
	if p, h := extendSplit(practice, heldOut, []LabeledCase{sized(99, "new"), sized(100, "big")}); p[len(p)-1].Expected != "new" && p[len(p)-2].Expected != "new" {
		t.Fatalf("the first example of a new answer was held back: %d and %d", len(p), len(h))
	}
}
