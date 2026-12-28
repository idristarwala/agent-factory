package errs_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func TestIsRefusedAndConflictUseErrorsAs(t *testing.T) {
	refused := fmt.Errorf("wrap: %w", errs.Refuse("no"))
	if !errs.IsRefused(refused) {
		t.Fatal("wrapped refusal should match")
	}
	conflict := fmt.Errorf("wrap: %w", errs.NewConflict("taken"))
	if !errs.IsConflict(conflict) {
		t.Fatal("wrapped conflict should match")
	}
	if errs.IsRefused(conflict) || errs.IsConflict(refused) {
		t.Fatal("refusal and conflict must stay distinct")
	}
}

func TestRateLimitedAs(t *testing.T) {
	err := fmt.Errorf("wrap: %w", errs.NewRateLimited("provider status 429"))
	if !errs.IsRateLimited(err) {
		t.Fatal("expected IsRateLimited")
	}
	var limited *errs.RateLimited
	if !errors.As(err, &limited) || limited.Reason != "provider status 429" {
		t.Fatalf("As failed: %#v", limited)
	}
	if errs.IsRateLimited(errs.Refuse("nope")) {
		t.Fatal("refusal is not a rate limit")
	}
}
