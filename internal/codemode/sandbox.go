package codemode

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/worklimit"
)

// TextEmbedder turns a batch of redacted texts into embedding vectors for
// optional embedding-backed theme clustering (reusing Factory.Embedder).
type TextEmbedder func(ctx context.Context, texts []string) ([][]float64, error)

// Limits cap one sandboxed CodeMode run.
type Limits struct {
	Timeout        time.Duration
	CPUSeconds     int
	MemoryMB       int
	MaxSteps       int
	MaxScript      int
	MaxRows        int
	Analytics      bool
	GrantedModules []string
	Embedder       TextEmbedder
}

func (l Limits) withDefaults() Limits {
	if l.Analytics {
		if l.Timeout <= 0 {
			l.Timeout = 15 * time.Second
		}
		if l.CPUSeconds <= 0 {
			l.CPUSeconds = 8
		}
		if l.MemoryMB <= 0 {
			l.MemoryMB = 64
		}
		if l.MaxSteps <= 0 {
			l.MaxSteps = DefaultAnalyticsMaxSteps
		}
		if l.MaxRows <= 0 {
			l.MaxRows = DefaultAnalyticsMaxRows
		}
	}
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
	hardSteps := HardMaxSteps
	if l.Analytics {
		hardSteps = HardAnalyticsMaxSteps
	}
	if l.MaxSteps > hardSteps {
		l.MaxSteps = hardSteps
	}
	if l.MaxScript <= 0 {
		l.MaxScript = DefaultMaxScript
	}
	if l.MaxRows <= 0 {
		l.MaxRows = DefaultAnalyticsMaxRows
	}
	hardRows := HardMaxRows
	// An operator who raised the record limit wants scripts to follow. A bad
	// setting is reported by the pattern helpers themselves.
	if lim, err := worklimit.Load(); err == nil {
		hardRows = max(hardRows, lim.Records)
	}
	if l.MaxRows > hardRows {
		l.MaxRows = hardRows
	}
	return l
}

// AnalyticsLimits is the discovery budget profile: larger gas, memory, and row caps
// that still terminate under hard sandbox limits.
func AnalyticsLimits() Limits {
	return Limits{Analytics: true}.withDefaults()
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
