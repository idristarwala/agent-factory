package steward

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func sized(size int, answer string) Case {
	return Case{ID: fmt.Sprintf("c%d", size), Input: map[string]any{"size": size}, Expected: answer, Evidence: []Evidence{{Name: "size", Status: model.EvidencePresent, Value: size}}}
}

func TestCaseInputKeepsEvidenceStatesApart(t *testing.T) {
	seen := map[string]model.EvidenceStatus{}
	for _, status := range []model.EvidenceStatus{model.EvidencePresent, model.EvidenceAbsent, model.EvidenceUnknown, model.EvidenceFailed} {
		key := inputKey(Case{Evidence: []Evidence{{Name: "x", Status: status}}})
		if other, ok := seen[key]; ok {
			t.Fatalf("%s reads the same as %s", status, other)
		}
		seen[key] = status
	}
	if got := CaseInput(sized(5, "small")); fmt.Sprint(got) != "map[size:5]" {
		t.Fatalf("present evidence reads %v", got)
	}
}

func TestExtendSplitKeepsSidesAndGrowsBoth(t *testing.T) {
	var first []Case
	for size := 0; size < 30; size++ {
		first = append(first, sized(size, []string{"small", "big"}[size%2]))
	}
	practice, heldOut := splitPastCases(first)
	if len(practice) != 20 || len(heldOut) != 10 {
		t.Fatalf("split %d and %d", len(practice), len(heldOut))
	}
	if p, h := ExtendSplit(practice, heldOut, []Case{heldOut[0], practice[0]}); len(p) != 21 || len(h) != 11 {
		t.Fatalf("a repeated input changed sides: %d and %d", len(p), len(h))
	}
	for size := 30; size < 60; size++ {
		practice, heldOut = ExtendSplit(practice, heldOut, []Case{sized(size, "big")})
	}
	if len(practice) != 40 || len(heldOut) != 20 {
		t.Fatalf("after 30 more cases the split is %d and %d", len(practice), len(heldOut))
	}
	if p, h := ExtendSplit(practice, heldOut, []Case{sized(99, "new"), sized(100, "big")}); p[len(p)-1].Expected != "new" && p[len(p)-2].Expected != "new" {
		t.Fatalf("the first example of a new answer was held back: %d and %d", len(p), len(h))
	}
}
