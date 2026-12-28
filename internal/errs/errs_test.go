package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestRateLimitedAs(t *testing.T) {
	err := fmt.Errorf("wrap: %w", NewRateLimited("provider status 429"))
	if !IsRateLimited(err) {
		t.Fatal("expected IsRateLimited")
	}
	var limited *RateLimited
	if !errors.As(err, &limited) || limited.Reason != "provider status 429" {
		t.Fatalf("As failed: %#v", limited)
	}
	if IsRateLimited(Refuse("nope")) {
		t.Fatal("refusal is not a rate limit")
	}
}
