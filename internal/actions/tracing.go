package actions

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/target"
)

func (s *Service) readTarget(caseID string, tgt target.Target, key string, expected map[string]any) target.Readback {
	ctx, span := obs.Start(s.Host.CallContext(caseID), "target.readback", obs.WithKind(obs.KindClient), obs.WithAttrs("agent_factory.target", tgt.Name()))
	defer span.End()
	read := readTarget(ctx, tgt, key, expected)
	span.Set("agent_factory.target.readback", read.State)
	if read.Err != "" {
		span.Fail("readback_failed", read.Err)
	}
	return read
}

func (s *Service) undoTarget(action model.Action, tgt target.Undoer) target.SendResult {
	ctx, span := obs.Start(s.Host.CallContext(action.CaseID), "target.undo", obs.WithKind(obs.KindClient), obs.WithAttrs("agent_factory.target", action.Target))
	var result target.SendResult
	if undo, ok := tgt.(target.ContextUndoer); ok {
		result = undo.UndoContext(ctx, action.Key, action.Content, action.PriorState)
	} else {
		result = tgt.Undo(action.Key, action.Content, action.PriorState)
	}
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
