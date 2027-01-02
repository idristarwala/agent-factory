package runtime

import (
	"context"
	"testing"
)

func TestCaseTraceContextKeepsParentCancel(t *testing.T) {
	r := New(newFakeHost())
	parent, cancel := context.WithCancel(context.Background())
	ctx, err := r.CaseTraceContext(parent, "case-1")
	if err == nil {
		t.Fatal("expected missing case error")
	}
	cancel()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("trace context stayed alive after parent cancel")
	}
}
