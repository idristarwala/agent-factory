package codemode

import (
	"context"
	"time"
)

// Limits cap one sandboxed CodeMode run.
type Limits struct {
	Timeout    time.Duration
	CPUSeconds int
	MemoryMB   int
	MaxSteps   int
	MaxScript  int
}

func (l Limits) withDefaults() Limits {
	if l.Timeout <= 0 {
		l.Timeout = 2 * time.Second
	}
	if l.CPUSeconds <= 0 {
		l.CPUSeconds = 1
	}
	if l.MemoryMB <= 0 {
		l.MemoryMB = DefaultMemoryMB
	}
	if l.MaxSteps <= 0 {
		l.MaxSteps = DefaultMaxSteps
		if l.CPUSeconds > 0 && l.CPUSeconds*DefaultMaxSteps > l.MaxSteps {
			l.MaxSteps = l.CPUSeconds * DefaultMaxSteps
		}
	}
	if l.MaxScript <= 0 {
		l.MaxScript = DefaultMaxScript
	}
	return l
}

// Run executes the script in-process with gas, allocation, and timeout caps.
func Run(ctx context.Context, script string, tools []string, host Host, limits Limits) (Result, error) {
	limits = limits.withDefaults()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	return EvalLimits(ctx, script, tools, host, limits)
}
