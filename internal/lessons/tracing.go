package lessons

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// gradedContext is for replays of cases whose result is known. Their content
// never reaches a trace backend.
func (s *Service) gradedContext() context.Context {
	return obs.WithoutContent(s.Host.CallContext(""))
}

// RecordJudge asks the judge model for notes on a lesson's replay.
func (s *Service) RecordJudge(lesson model.Lesson, result map[string]any, cases int) {
	ctx, span := obs.Start(obs.WithDomain(s.gradedContext(), lesson.DomainID), "review.judge", obs.WithAttrs(
		"agent_factory.review.role", "judge",
		"agent_factory.lesson.id", lesson.ID,
		"agent_factory.cases.count", cases,
	))
	defer span.End()
	s.recordJudge(ctx, lesson, result, cases)
	_, asked := result["judge_provider"]
	_, answered := result["judge_notes"]
	span.Set("agent_factory.review.model_called", s.Host.ProviderFor(providers.RoleJudge) != nil)
	if asked && !answered {
		span.Fail("no_verdict", "the judge gave no readable answer")
	}
}
