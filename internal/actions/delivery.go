package actions

import (
	"context"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func targetSupportsUndo(tgt target.Target) bool {
	if tgt == nil {
		return false
	}
	if u, ok := tgt.(target.Undoer); ok {
		return u.SupportsUndo()
	}
	return tgt.Capabilities().SupportsUndo
}

func (s *Service) capturePriorState(tgt target.Target) map[string]any {
	if tgt == nil {
		return nil
	}
	state, err := tgt.ReadState()
	if err != nil {
		return nil
	}
	return cloneMap(state)
}

func (s *Service) capturePriorStateContext(ctx context.Context, tgt target.Target) map[string]any {
	if tgt == nil {
		return nil
	}
	state, err := readTargetState(ctx, tgt)
	if err != nil {
		return nil
	}
	return cloneMap(state)
}

func (s *Service) VerifyDelivery(actionID string) (model.Action, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	switch action.State {
	case model.ActionConfirmed, model.ActionSent, model.ActionUnknown, model.ActionShadowed, model.ActionUndone:
	default:
		return model.Action{}, s.Host.Refuse("Verify", "only a delivered change can be verified")
	}
	if action.Shadow {
		expected := action.Content
		if action.State == model.ActionUndone {
			expected = action.PriorState
		}
		verification := model.DeliveryVerification{
			State: model.VerifyMatched, Observed: cloneMap(expected), VerifiedAt: s.Host.Clock().NowISO(),
			Note: "practice mode recorded the payload without sending",
		}
		action.Verification = &verification
		if err := s.Host.Save("action", action.ID, action); err != nil {
			return model.Action{}, err
		}
		return action, nil
	}
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil {
		return model.Action{}, s.Host.Refuse("Verify", "unknown target "+action.Target)
	}
	expected := action.Content
	if action.State == model.ActionUndone {
		expected = action.PriorState
	}
	read := readTarget(s.Host.CallContext(action.CaseID), tgt, action.Key, expected)
	verification := model.DeliveryVerification{
		State: read.State, Observed: read.Observed, VerifiedAt: s.Host.Clock().NowISO(), Note: read.Note, Error: read.Err,
	}
	if verification.State == "" {
		verification.State = model.VerifyStillWaiting
	}
	action.Verification = &verification
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	s.Host.Event("verify_delivery", map[string]any{"action_id": action.ID, "state": verification.State})
	return action, nil
}

func readTarget(ctx context.Context, tgt target.Target, key string, expected map[string]any) target.Readback {
	if v, ok := tgt.(target.ContextVerifier); ok {
		return v.VerifyContext(ctx, key, expected)
	}
	if v, ok := tgt.(target.Verifier); ok {
		return v.Verify(key, expected)
	}
	state, err := readTargetState(ctx, tgt)
	if err != nil {
		return target.Readback{State: model.VerifyStillWaiting, Note: "target state cannot be read", Err: err.Error()}
	}
	if contentObserved(state, expected) {
		return target.Readback{State: model.VerifyMatched, Observed: state, Note: "readback matches the delivered change"}
	}
	if tgt.Capabilities().CanLookup {
		found := lookupTarget(ctx, tgt, key)
		if found == nil || found.Applied == nil {
			return target.Readback{State: model.VerifyStillWaiting, Observed: state, Note: "delivered key is not visible yet"}
		}
	}
	return target.Readback{State: model.VerifyNotMatched, Observed: state, Note: "readback differs from the delivered change"}
}

func contentObserved(observed, expected map[string]any) bool {
	if expected == nil {
		return true
	}
	for k, want := range expected {
		got, ok := observed[k]
		if !ok || fmt.Sprint(got) != fmt.Sprint(want) {
			return false
		}
	}
	return true
}

func (s *Service) UndoDelivery(actionID, actorID, reason string) (model.Action, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Action{}, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.Action{}, err
	}
	if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
		return model.Action{}, s.Host.Refuse("Undo", "undo needs decide or act authority")
	}
	return s.ReverseDelivery(actionID, actorID, reason)
}

func (s *Service) ReverseDelivery(actionID, actorID, reason string) (model.Action, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	if action.State == model.ActionUndone {
		return model.Action{}, errs.NewConflict("this delivery was already undone")
	}
	if action.State != model.ActionConfirmed {
		return model.Action{}, s.Host.Refuse("Undo", "only a confirmed delivery can be undone")
	}
	if action.Shadow {
		return model.Action{}, s.Host.Refuse("Undo", "practice mode did not send a change, so there is nothing to reverse")
	}
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil {
		return model.Action{}, s.Host.Refuse("Undo", "unknown target "+action.Target)
	}
	if !targetSupportsUndo(tgt) {
		return model.Action{}, s.Host.Refuse("Undo", "this target does not support reversal; the delivered change cannot be undone automatically")
	}
	undoer, ok := tgt.(target.Undoer)
	if !ok {
		return model.Action{}, s.Host.Refuse("Undo", "this target does not support reversal; the delivered change cannot be undone automatically")
	}
	action.UndoReason = first(reason, "reversed by operator")
	action.UndoneBy = actorID
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	s.Host.Event("undo_intent", map[string]any{"action_id": action.ID, "actor_id": actorID, "reason": action.UndoReason})
	var result target.SendResult
	if undo, ok := tgt.(target.ContextUndoer); ok {
		result = undo.UndoContext(s.Host.CallContext(action.CaseID), action.Key, action.Content, action.PriorState)
	} else {
		result = undoer.Undo(action.Key, action.Content, action.PriorState)
	}
	if result.LostReply || result.Applied == nil {
		action.State = model.ActionUnknown
		if err := s.Host.Save("action", action.ID, action); err != nil {
			return model.Action{}, err
		}
		receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: first(result.Proof, "undo outcome is unknown"), RecordedAt: s.Host.Clock().NowISO()}
		_ = s.Host.Save("receipt", receipt.ID, receipt)
		return action, s.Host.Refuse("Undo", first(result.Proof, "undo outcome is unknown"))
	}
	if !*result.Applied {
		if result.Proof == "already undone" {
			return model.Action{}, errs.NewConflict("this delivery was already undone")
		}
		return model.Action{}, s.Host.Refuse("Undo", first(result.Proof, "the target refused undo"))
	}
	action.State = model.ActionUndone
	action.UndoneBy = actorID
	action.UndoReason = first(reason, "reversed by operator")
	action.UndoneAt = s.Host.Clock().NowISO()
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	s.Host.Event("undo_delivery", map[string]any{
		"action_id": action.ID, "actor_id": actorID, "reason": action.UndoReason, "proof": result.Proof,
	})
	s.Host.AttributeUndoDrift(action)
	verified, err := s.VerifyDelivery(action.ID)
	if err != nil {
		return action, nil
	}
	return verified, nil
}

func (s *Service) autoVerify(action model.Action) model.Action {
	verified, err := s.VerifyDelivery(action.ID)
	if err != nil {
		return action
	}
	return verified
}
