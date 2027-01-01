package steward

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestFinalTestSkippedWhenUnaffordable(t *testing.T) {
	_, budget := WithBudget(context.Background(), 1, nil)
	budget.SetSpent(0.9)
	held := make([]Case, 10)
	r := &run{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	err := r.prepareFinalTest()
	if err == nil || !strings.Contains(err.Error(), "final test was skipped") {
		t.Fatalf("unaffordable test was allowed: %v", err)
	}
}

func TestFinalTestShrinksOnlyWhenASubsetIsMeaningful(t *testing.T) {
	_, budget := WithBudget(context.Background(), 10, nil)
	// 16 held-back cases, $0.10 each, two designs, 1.5 margin: $4.80 for the full test.
	held := make([]Case, 16)
	r := &run{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.SetSpent(7.4) // $2.60 left, enough for 8 cases and not for 16
	if err := r.prepareFinalTest(); err != nil {
		t.Fatal(err)
	}
	if len(r.finalTest) != 8 || !strings.Contains(r.finalNote, "8 of 16") {
		t.Fatalf("subset %d note %q", len(r.finalTest), r.finalNote)
	}

	r = &run{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.SetSpent(8.5) // $1.50 left, enough for 5 cases, below the floor of 6
	if err := r.prepareFinalTest(); err == nil || !strings.Contains(err.Error(), "final test was skipped") {
		t.Fatalf("a subset that is too small was used: %v cases %d", err, len(r.finalTest))
	}

	// 1.80 / 0.30 can land just below 6 in floating point. Six cases still fit.
	r = &run{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.SetSpent(8.2)
	if err := r.prepareFinalTest(); err != nil {
		t.Fatal(err)
	}
	if len(r.finalTest) != 6 {
		t.Fatalf("rounding dropped a meaningful subset: %d", len(r.finalTest))
	}
}
