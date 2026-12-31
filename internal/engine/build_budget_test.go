package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestParallelCallsCannotPassTheLimitTogether(t *testing.T) {
	ctx, budget := withBuildBudget(context.Background(), 1)
	held, err := budget.take(teamCalls)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error)
	go func() {
		_, err := budget.take(teamCalls)
		first <- err
	}()
	select {
	case <-first:
		t.Fatal("a second call started before the first showed its price")
	case <-time.After(50 * time.Millisecond):
	}
	budget.pay(teamCalls, held, 0.4)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	budget.pay(teamCalls, 0.4, 0)
	// One more call of 0.4 fits. The next has to wait for what it really costs.
	if held, err = budget.take(teamCalls); err != nil || held != 0.4 {
		t.Fatalf("held %v err %v", held, err)
	}
	waited := make(chan error)
	go func() {
		_, err := budget.take(teamCalls)
		waited <- err
	}()
	select {
	case <-waited:
		t.Fatal("a third call did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	budget.pay(teamCalls, held, 0.1)
	if err := <-waited; err != nil {
		t.Fatalf("the money that came back was not used: %v", err)
	}
	budget.pay(teamCalls, 0.4, 0.4)
	if budget.exceeded() != nil || ctx.Err() != nil {
		t.Fatal("the build stopped before a call was refused")
	}
	if _, err := budget.take(teamCalls); err == nil || budget.exceeded() == nil || ctx.Err() == nil {
		t.Fatal("a call that does not fit went ahead")
	}
	if budget.total() > 1 {
		t.Fatalf("spent %v", budget.total())
	}
}

func TestFinalTestSkippedWhenUnaffordable(t *testing.T) {
	_, budget := withBuildBudget(context.Background(), 1)
	budget.spent = 0.9
	held := make([]LabeledCase, 10)
	r := &stewardRun{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	err := r.prepareFinalTest()
	if err == nil || !strings.Contains(err.Error(), "final test was skipped") {
		t.Fatalf("unaffordable test was allowed: %v", err)
	}
}

func TestFinalTestShrinksOnlyWhenASubsetIsMeaningful(t *testing.T) {
	_, budget := withBuildBudget(context.Background(), 10)
	// 16 held-back cases, $0.10 each, two designs, 1.5 margin: $4.80 for the full test.
	held := make([]LabeledCase, 16)
	r := &stewardRun{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.spent = 7.4 // $2.60 left, enough for 8 cases and not for 16
	if err := r.prepareFinalTest(); err != nil {
		t.Fatal(err)
	}
	if len(r.finalTest) != 8 || !strings.Contains(r.finalNote, "8 of 16") {
		t.Fatalf("subset %d note %q", len(r.finalTest), r.finalNote)
	}

	r = &stewardRun{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.spent = 8.5 // $1.50 left, enough for 5 cases, below the floor of 6
	if err := r.prepareFinalTest(); err == nil || !strings.Contains(err.Error(), "final test was skipped") {
		t.Fatalf("a subset that is too small was used: %v cases %d", err, len(r.finalTest))
	}

	// 1.80 / 0.30 can land just below 6 in floating point. Six cases still fit.
	r = &stewardRun{heldOut: held, caseUSD: 0.1, budget: budget, build: model.SwarmBuild{Kind: "build"}}
	budget.spent = 8.2
	if err := r.prepareFinalTest(); err != nil {
		t.Fatal(err)
	}
	if len(r.finalTest) != 6 {
		t.Fatalf("rounding dropped a meaningful subset: %d", len(r.finalTest))
	}
}
