package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
)

// InvokeInvestigationToolForTest exposes handleInvestigationTool to external engine_test tests.
func (f *Factory) InvokeInvestigationToolForTest(ctx context.Context, c model.Case, d model.Domain, name string, args map[string]any) (any, error) {
	got, _, err := f.handleInvestigationTool(ctx, c, d, name, args)
	return got, err
}
