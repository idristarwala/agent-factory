// Package replication judges promotion by the worst of N fresh runs.
package replication

import (
	"fmt"
	"math"
)

const (
	DefaultN         = 3
	DefaultThreshold = 1.0
	DefaultCostUSD   = 0.01
)

// Run is one scored replication attempt.
type Run struct {
	Index     int
	Seed      int64
	SessionID string
	Score     float64
	Passed    bool
	Error     string
	DoneOK    bool
}

// Summary is the worst-of-N judgment.
type Summary struct {
	N         int
	Worst     float64
	Mean      float64
	Passed    bool
	Reason    string
	Completed int
}

// NormalizeN returns DefaultN when n is unset or invalid.
func NormalizeN(n int) int {
	if n <= 0 {
		return DefaultN
	}
	return n
}

// NormalizeThreshold returns DefaultThreshold when unset.
func NormalizeThreshold(threshold float64) float64 {
	if threshold == 0 {
		return DefaultThreshold
	}
	return threshold
}

// WorstOfN selects the worst score. Failed or errored runs, and runs whose
// score is not a finite number, count as 0. A threshold that is not finite fails.
// Fewer than n completed runs fails the gate. Ties keep the shared score.
func WorstOfN(runs []Run, n int, threshold float64) Summary {
	n = NormalizeN(n)
	threshold = NormalizeThreshold(threshold)
	out := Summary{N: n, Worst: math.Inf(1)}
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		out.Worst = 0
		out.Reason = "the promotion threshold is not a finite number"
		return out
	}
	if len(runs) < n {
		out.Worst = 0
		out.Reason = fmt.Sprintf("fewer than %d replication runs completed", n)
		return out
	}
	var sum float64
	failed := false
	for i := 0; i < n; i++ {
		run := runs[i]
		score := run.Score
		if run.Error != "" || !run.Passed || !run.DoneOK || math.IsNaN(score) || math.IsInf(score, 0) {
			score = 0
			failed = true
		}
		if score < out.Worst {
			out.Worst = score
		}
		sum += score
		out.Completed++
	}
	if math.IsInf(out.Worst, 1) {
		out.Worst = 0
	}
	out.Mean = sum / float64(n)
	if failed {
		out.Passed = false
		out.Reason = "a replication run failed or errored; worst of N does not meet the promotion threshold"
		return out
	}
	if out.Worst+1e-12 < threshold {
		out.Passed = false
		out.Reason = fmt.Sprintf("worst of %d runs is %.6f, below threshold %.6f", n, out.Worst, threshold)
		return out
	}
	out.Passed = true
	out.Reason = fmt.Sprintf("worst of %d runs meets threshold %.6f", n, threshold)
	return out
}

// ReportFields is the public worst-of-N report shape.
func ReportFields(n int, worst, mean float64) map[string]any {
	return map[string]any{"n": NormalizeN(n), "worst": worst, "mean": mean}
}
