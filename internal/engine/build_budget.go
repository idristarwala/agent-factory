package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/steward"
)

type buildBudgetKey = steward.BudgetKey

func budgetFrom(ctx context.Context) *buildBudget {
	budget, _ := ctx.Value(buildBudgetKey{}).(*buildBudget)
	return budget
}
