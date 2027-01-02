package errs_test

import (
	"errors"
	"testing"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func TestEachErrorNamesItsTypeForATrace(t *testing.T) {
	for want, err := range map[string]error{
		"refused":    errs.Refuse("x"),
		"conflict":   errs.NewConflict("x"),
		"forbidden":  errs.NewForbidden("x"),
		"not_found":  errs.NewNotFound("x"),
		"rate_limit": errs.NewRateLimited("x"),
	} {
		var typed interface{ ErrorType() string }
		if !errors.As(err, &typed) || typed.ErrorType() != want || err.Error() != "x" {
			t.Errorf("%T does not report %q", err, want)
		}
	}
}
