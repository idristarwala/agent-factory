package engine

import (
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

func (f *Factory) capturePriorState(tgt target.Target) map[string]any {
	if tgt == nil {
		return nil
	}
	state, err := tgt.ReadState()
	if err != nil {
		return nil
	}
	return cloneMap(state)
}

func (f *Factory) VerifyDelivery(actionID string) (model.Action, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	switch action.State {
	case model.ActionConfirmed, model.ActionSent, model.ActionUnknown, model.ActionShadowed, model.ActionUndone:
	default:
		return model.Action{}, f.refuse("Verify", "only a delivered change can be verified")
	}
	if action.Shadow {
		expected := action.Content
		if action.State == model.ActionUndone {
			expected = action.PriorState
		}
		verification := model.DeliveryVerification{
			State: model.VerifyMatched, Observed: cloneMap(expected), VerifiedAt: f.Clock.NowISO(),
			Note: "practice mode recorded the payload without sending",
		}
		action.Verification = &verification
		if err := f.save("action", action.ID, action); err != nil {
			return model.Action{}, err
		}
		return action, nil
	}
	tgt := f.targetFor(action.Target)
	if tgt == nil {
		return model.Action{}, f.refuse("Verify", "unknown target "+action.Target)
	}
	expected := action.Content
	if action.State == model.ActionUndone {
		expected = action.PriorState
	}
	read := readTarget(tgt, action.Key, expected)
	verification := model.DeliveryVerification{
		State: read.State, Observed: read.Observed, VerifiedAt: f.Clock.NowISO(), Note: read.Note, Error: read.Err,
	}
	if verification.State == "" {
		verification.State = model.VerifyStillWaiting
	}
	action.Verification = &verification
	if err := f.save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	f.event("verify_delivery", map[string]any{"action_id": action.ID, "state": verification.State})
	return action, nil
}

func readTarget(tgt target.Target, key string, expected map[string]any) target.Readback {
	if v, ok := tgt.(target.Verifier); ok {
		return v.Verify(key, expected)
	}
	state, err := tgt.ReadState()
	if err != nil {
		return target.Readback{State: model.VerifyStillWaiting, Note: "target state cannot be read", Err: err.Error()}
	}
	if contentObserved(state, expected) {
		return target.Readback{State: model.VerifyMatched, Observed: state, Note: "readback matches the delivered change"}
	}
	if tgt.Capabilities().CanLookup {
		found := tgt.Lookup(key)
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

func (f *Factory) UndoDelivery(actionID, actorID, reason string) (model.Action, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	d, err := f.getDomain(action.DomainID)
	if err != nil {
		return model.Action{}, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.Action{}, err
	}
	if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
		return model.Action{}, f.refuse("Undo", "undo needs decide or act authority")
	}
	return f.reverseDelivery(actionID, actorID, reason)
}

func (f *Factory) reverseDelivery(actionID, actorID, reason string) (model.Action, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Action{}, err
	}
	if action.State == model.ActionUndone {
		return model.Action{}, errs.NewConflict("this delivery was already undone")
	}
	if action.State != model.ActionConfirmed {
		return model.Action{}, f.refuse("Undo", "only a confirmed delivery can be undone")
	}
	if action.Shadow {
		return model.Action{}, f.refuse("Undo", "practice mode did not send a change, so there is nothing to reverse")
	}
	tgt := f.targetFor(action.Target)
	if tgt == nil {
		return model.Action{}, f.refuse("Undo", "unknown target "+action.Target)
	}
	if !targetSupportsUndo(tgt) {
		return model.Action{}, f.refuse("Undo", "this target does not support reversal; the delivered change cannot be undone automatically")
	}
	undoer, ok := tgt.(target.Undoer)
	if !ok {
		return model.Action{}, f.refuse("Undo", "this target does not support reversal; the delivered change cannot be undone automatically")
	}
	action.UndoReason = first(reason, "reversed by operator")
	action.UndoneBy = actorID
	if err := f.save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	f.event("undo_intent", map[string]any{"action_id": action.ID, "actor_id": actorID, "reason": action.UndoReason})
	result := undoer.Undo(action.Key, action.Content, action.PriorState)
	if result.LostReply || result.Applied == nil {
		action.State = model.ActionUnknown
		if err := f.save("action", action.ID, action); err != nil {
			return model.Action{}, err
		}
		receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: first(result.Proof, "undo outcome is unknown"), RecordedAt: f.Clock.NowISO()}
		_ = f.save("receipt", receipt.ID, receipt)
		return action, f.refuse("Undo", first(result.Proof, "undo outcome is unknown"))
	}
	if !*result.Applied {
		if result.Proof == "already undone" {
			return model.Action{}, errs.NewConflict("this delivery was already undone")
		}
		return model.Action{}, f.refuse("Undo", first(result.Proof, "the target refused undo"))
	}
	action.State = model.ActionUndone
	action.UndoneBy = actorID
	action.UndoReason = first(reason, "reversed by operator")
	action.UndoneAt = f.Clock.NowISO()
	if err := f.save("action", action.ID, action); err != nil {
		return model.Action{}, err
	}
	f.event("undo_delivery", map[string]any{
		"action_id": action.ID, "actor_id": actorID, "reason": action.UndoReason, "proof": result.Proof,
	})
	f.attributeUndoDrift(action)
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		return action, nil
	}
	return verified, nil
}

func (f *Factory) autoVerify(action model.Action) model.Action {
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		return action
	}
	return verified
}
