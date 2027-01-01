package codemode_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestRuntimeSizedStarlarkAllocStopsAtMemoryCap(t *testing.T) {
	script := `
n = 100000
s = "x" * n
a = [s] * 1000
result = len(a)
`
	_, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{
		Timeout: 2 * time.Second, MemoryMB: 1, MaxSteps: 100000,
	})
	if err == nil {
		t.Fatal("runtime-sized allocation must stop at MemoryMB")
	}
	if !strings.Contains(err.Error(), "allocation") && !strings.Contains(err.Error(), "MB") && !strings.Contains(err.Error(), "memory") {
		t.Fatalf("expected memory/allocation error, err=%v", err)
	}
}
