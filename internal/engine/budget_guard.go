package engine

import "github.com/idristarwala/agent-factory/internal/observe"

// BudgetGuard enforces a hard cost cap outside the agent loop.
type BudgetGuard = observe.BudgetGuard

func NewBudgetGuard(limit float64) *BudgetGuard {
	return observe.NewBudgetGuard(limit)
}

type scheduledWork struct {
	Key           string
	ExpectedValue float64
	EstimatedCost float64
	Score         float64
}

func rankByValuePerCost(items []scheduledWork) []scheduledWork {
	out := append([]scheduledWork{}, items...)
	for i := range out {
		cost := out[i].EstimatedCost
		if cost <= 0 {
			cost = 1e-9
		}
		out[i].Score = out[i].ExpectedValue / cost
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Score > out[i].Score || (out[j].Score == out[i].Score && out[j].Key < out[i].Key) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
