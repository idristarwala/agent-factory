package errs_test

import (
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
