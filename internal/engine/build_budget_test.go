package engine

import (
	"context"
	"testing"
	"time"
)

func TestParallelCallsCannotPassTheLimitTogether(t *testing.T) {
	ctx, budget := withBuildBudget(context.Background(), 1)
	held, err := budget.Take(teamCalls)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error)
	go func() {
		_, err := budget.Take(teamCalls)
		first <- err
	}()
	select {
	case <-first:
		t.Fatal("a second call started before the first showed its price")
	case <-time.After(50 * time.Millisecond):
	}
	budget.Pay(teamCalls, held, 0.4)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	budget.Pay(teamCalls, 0.4, 0)
	// One more call of 0.4 fits. The next has to wait for what it really costs.
	if held, err = budget.Take(teamCalls); err != nil || held != 0.4 {
		t.Fatalf("held %v err %v", held, err)
	}
	waited := make(chan error)
	go func() {
		_, err := budget.Take(teamCalls)
		waited <- err
	}()
	select {
	case <-waited:
		t.Fatal("a third call did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	budget.Pay(teamCalls, held, 0.1)
	if err := <-waited; err != nil {
		t.Fatalf("the money that came back was not used: %v", err)
	}
	budget.Pay(teamCalls, 0.4, 0.4)
	if budget.Exceeded() != nil || ctx.Err() != nil {
		t.Fatal("the build stopped before a call was refused")
	}
	if _, err := budget.Take(teamCalls); err == nil || budget.Exceeded() == nil || ctx.Err() == nil {
		t.Fatal("a call that does not fit went ahead")
	}
	if budget.Total() > 1 {
		t.Fatalf("spent %v", budget.Total())
	}
}
