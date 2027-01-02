package actions

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/target"
)

// targetContext is the running step of the case. Reads and reversals finish
// even when the worker that asked for them is stopped.
func (s *Service) targetContext(caseID string) context.Context {
	return obs.Detach(s.Host.CallContext(caseID))
}

// target returns the configured target, with the case's trace on its calls.
func (s *Service) target(caseID, name string) target.Target {
	tgt := s.Host.TargetFor(name)
	if tgt == nil {
		return nil
	}
	return target.Bind(s.targetContext(caseID), tgt)
}

func (s *Service) readTarget(caseID string, tgt target.Target, key string, expected map[string]any) target.Readback {
	ctx, span := obs.Start(s.targetContext(caseID), "target.readback", obs.WithKind(obs.KindClient), obs.WithAttrs("agent_factory.target", tgt.Name()))
	defer span.End()
	read := readTarget(target.Bind(ctx, tgt), key, expected)
	span.Set("agent_factory.target.readback", read.State)
	if read.Err != "" {
		span.Fail("readback_failed", read.Err)
	}
	return read
}

func (s *Service) undoTarget(action model.Action, tgt target.Undoer) target.SendResult {
	ctx, span := obs.Start(s.targetContext(action.CaseID), "target.undo", obs.WithKind(obs.KindClient), obs.WithAttrs("agent_factory.target", action.Target))
	if binder, ok := tgt.(target.ContextBinder); ok {
		if bound, ok := binder.WithContext(ctx).(target.Undoer); ok {
			tgt = bound
		}
	}
	result := tgt.Undo(action.Key, action.Content, action.PriorState)
	endSend(span, result)
	return result
}

func endSend(span *obs.Span, result target.SendResult) {
	outcome := "refused"
	switch {
	case result.LostReply || result.Applied == nil:
		outcome = "unknown"
		span.Fail("reply_lost", result.Proof)
	case *result.Applied:
		outcome = "applied"
	}
	span.Set("agent_factory.target.outcome", outcome)
	span.End()
}
