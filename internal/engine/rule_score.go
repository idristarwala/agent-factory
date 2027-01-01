package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

// scoreRules answers cases with the domain as it runs now and exactly these rules.
func (f *Factory) scoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []steward.Case) model.SwarmScore {
	// The mistakes made here teach the factory, and the web may hold the answers.
	d.WebSearch.Enabled = false
	return f.scoreCases(ctx, d.ID, cases, d.TeamMode == model.TeamSpecialists, func() (*Factory, func(), error) {
		scratch, cleanup, err := f.scratchEvalFactory(d, "live")
		if err != nil {
			return nil, nil, err
		}
		if err := scratch.installRules(d.ID, rules); err != nil {
			cleanup()
			return nil, nil, err
		}
		return scratch, cleanup, nil
	})
}
