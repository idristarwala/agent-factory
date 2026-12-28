package engine

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) Preview(caseID, targetName string, content, reliedOn map[string]any, rev model.Reversibility, lessonIDs []string, undoOf string) (model.Action, model.Preview, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	tgt := f.Targets[targetName]
	if tgt == nil {
		return model.Action{}, model.Preview{}, f.refuse("Preview", "unknown target "+targetName)
	}
	warning := ""
	if _, err := tgt.ReadState(); err != nil {
		if d.RequireTargetStateForPreview {
			return model.Action{}, model.Preview{}, f.refuse("Preview", "the target's current state cannot be read and the domain requires it")
		}
		warning = "target state could not be read"
	}
	if !tgt.Capabilities().ConditionalOnFacts {
		extra := "the target cannot enforce that relied-on facts stay unchanged"
		if warning != "" {
			warning += "; " + extra
		} else {
			warning = extra
		}
	}
	hash, err := canonical.Hash(content)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	action := model.Action{
		ID: ids.New("act"), CaseID: c.ID, DomainID: d.ID, Target: targetName, Content: content, ReliedOn: reliedOn,
		Key: ids.New("key"), Reversibility: rev, State: model.ActionProposed, LessonIDs: lessonIDs, CreatedAt: f.Clock.NowISO(), UndoOf: undoOf,
	}
	preview := model.Preview{
		ID: ids.New("prv"), ActionID: action.ID, ExactContent: content, Reach: "target " + targetName,
		Reversibility: rev, TargetCanEnforceConditions: tgt.Capabilities().ConditionalOnFacts, Warning: warning,
		CreatedAt: f.Clock.NowISO(), ContentHash: hash,
	}
	action.PreviewID = preview.ID
	_ = f.save("action", action.ID, action)
	_ = f.save("preview", preview.ID, preview)
	f.event("preview", map[string]any{"action_id": action.ID, "preview_id": preview.ID})
	return action, preview, nil
}

func (f *Factory) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	raw, _ := f.Store.Get("preview", previewID)
	if raw == nil {
		return model.Authorization{}, f.refuse("Authorize", "unknown preview")
	}
	preview, _ := decode[model.Preview](raw)
	action, err := f.getAction(preview.ActionID)
	if err != nil {
		return model.Authorization{}, err
	}
	c, _ := f.getCase(action.CaseID)
	d, _ := f.getDomain(action.DomainID)
	if action.Flagged {
		return model.Authorization{}, f.refuse("Authorize", first(action.FlagReason, "action is flagged"))
	}
	if action.Reversibility != model.RestoredExactly && d.HighRiskRequiresTwoPeople && (secondActor == "" || secondActor == actorID) {
		return model.Authorization{}, f.refuse("Authorize", "irreversible or offset-only changes need a stronger approval")
	}
	if standingID != "" {
		perm, err := f.getPermission(standingID)
		if err != nil {
			return model.Authorization{}, err
		}
		if err := f.assertPermission(perm, d, c, "act", 0); err != nil {
			return model.Authorization{}, f.refuse("Authorize", err.Error())
		}
		action.StandingPermissionID = standingID
	} else {
		person, err := f.person(actorID)
		if err != nil {
			return model.Authorization{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Authorization{}, f.refuse("Authorize", "the person or standing permission does not cover it")
		}
	}
	if hours == 0 {
		hours = 1
	}
	auth := model.Authorization{
		ID: ids.New("auth"), ActionID: action.ID, PreviewID: preview.ID, ContentHash: preview.ContentHash,
		ActorID: actorID, StandingPermissionID: standingID, ExpiresAt: f.Clock.Now().Add(time.Duration(hours * float64(time.Hour))).UTC().Format(time.RFC3339Nano),
		CreatedAt: f.Clock.NowISO(),
	}
	action.State = model.ActionAuthorized
	action.AuthorizationID = auth.ID
	_ = f.save("authorization", auth.ID, auth)
	_ = f.save("action", action.ID, action)
	f.event("authorize", map[string]any{"authorization_id": auth.ID, "action_id": action.ID})
	return auth, nil
}

func (f *Factory) Execute(actionID string, content map[string]any) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if action.AuthorizationID == "" {
		return model.Receipt{}, f.refuse("Execute", "no authorization")
	}
	raw, _ := f.Store.Get("authorization", action.AuthorizationID)
	if raw == nil {
		return model.Receipt{}, f.refuse("Execute", "no authorization")
	}
	auth, _ := decode[model.Authorization](raw)
	send := content
	if send == nil {
		send = action.Content
	}
	hash, _ := canonical.Hash(send)
	if hash != auth.ContentHash {
		return model.Receipt{}, f.refuse("Execute", "content differs from what was authorized")
	}
	tgt := f.Targets[action.Target]
	current := map[string]any{}
	if tgt != nil {
		if state, err := tgt.ReadState(); err == nil {
			current = state
		}
	}
	for fact, expected := range action.ReliedOn {
		if fmt.Sprint(current[fact]) != fmt.Sprint(expected) {
			auth.Void = true
			auth.VoidReason = "relied-on facts changed"
			action.State = model.ActionVoid
			_ = f.save("authorization", auth.ID, auth)
			_ = f.save("action", action.ID, action)
			return model.Receipt{}, f.refuse("Execute", "relied-on facts differ from what was authorized")
		}
	}
	err = f.Store.Tx(func(tx *sql.Tx) error {
		fresh, err := f.Store.UseAuthorization(tx, auth.ID, hash, f.Clock.NowISO())
		if err != nil {
			return err
		}
		_ = fresh
		if action.StandingPermissionID != "" {
			perm, err := f.getPermission(action.StandingPermissionID)
			if err != nil {
				return err
			}
			if perm.Withdrawn || !perm.Active {
				return errs.Refuse("standing permission was withdrawn")
			}
		}
		action.State = model.ActionSent
		action.SentAt = f.Clock.NowISO()
		return f.Store.PutTx(tx, "action", action.ID, action)
	})
	if err != nil {
		return model.Receipt{}, f.refuse("Execute", err.Error())
	}
	result := tgt.Send(action.Key, send, action.ReliedOn)
	outcome := model.ReceiptUnknown
	proof := result.Proof
	if result.LostReply || result.Applied == nil {
		action.State = model.ActionUnknown
	} else if *result.Applied {
		outcome = model.ReceiptConfirmed
		action.State = model.ActionConfirmed
	} else {
		outcome = model.ReceiptDidNotHappen
		action.State = model.ActionDidNotHappen
	}
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: outcome, Proof: proof, RecordedAt: f.Clock.NowISO()}
	_ = f.save("receipt", receipt.ID, receipt)
	_ = f.save("action", action.ID, action)
	if outcome == model.ReceiptUnknown {
		c, _ := f.getCase(action.CaseID)
		_, _ = f.setCondition(c, model.CaseWaitingForOutside, "")
	}
	f.event("execute", map[string]any{"action_id": action.ID, "outcome": outcome})
	return receipt, nil
}

func (f *Factory) Settle(actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if action.State != model.ActionUnknown {
		return model.Receipt{}, f.refuse("Settle", "only an unknown receipt is settled")
	}
	tgt := f.Targets[action.Target]
	if tgt.Capabilities().RemembersKey && tgt.Remembers(action.Key) {
		result := tgt.Send(action.Key, action.Content, action.ReliedOn)
		if result.Applied != nil && *result.Applied {
			return f.correctReceipt(action, model.ReceiptConfirmed, result.Proof)
		}
		if result.Applied != nil && !*result.Applied {
			return f.correctReceipt(action, model.ReceiptDidNotHappen, result.Proof)
		}
		return f.latestReceipt(action.ID)
	}
	if tgt.Capabilities().CanLookup {
		found := tgt.Lookup(action.Key)
		if found != nil && found.Applied != nil && *found.Applied {
			return f.correctReceipt(action, model.ReceiptConfirmed, found.Proof)
		}
		sentAt := action.SentAt
		if sentAt == "" {
			sentAt = action.CreatedAt
		}
		waited := f.Clock.Now().Sub(parseTime(sentAt)).Seconds()
		if found != nil && found.Applied == nil && waited < tgt.Capabilities().LongestDelaySeconds {
			return model.Receipt{}, f.refuse("Settle", "not found counts only after the target's longest possible delay")
		}
		if found != nil && found.Proof == "not found" && waited >= tgt.Capabilities().LongestDelaySeconds {
			return f.correctReceipt(action, model.ReceiptDidNotHappen, "not found after longest delay")
		}
	}
	if personOutcome == nil {
		return model.Receipt{}, f.refuse("Settle", "the target supports neither repeats nor lookups; a person must settle unknown")
	}
	return f.correctReceipt(action, *personOutcome, "person settled the unknown outcome")
}

func (f *Factory) latestReceipt(actionID string) (model.Receipt, error) {
	all, _ := f.Store.All("receipt")
	var last model.Receipt
	found := false
	for _, raw := range all {
		if raw["action_id"] == actionID {
			last, _ = decode[model.Receipt](raw)
			found = true
		}
	}
	if !found {
		return last, errs.Refuse("no receipt")
	}
	return last, nil
}

func (f *Factory) correctReceipt(action model.Action, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	prev, err := f.latestReceipt(action.ID)
	corr := ""
	if err == nil {
		corr = prev.ID
	}
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: outcome, Proof: proof, RecordedAt: f.Clock.NowISO(), CorrectionOf: corr}
	switch outcome {
	case model.ReceiptConfirmed:
		action.State = model.ActionConfirmed
	case model.ReceiptDidNotHappen:
		action.State = model.ActionDidNotHappen
	default:
		action.State = model.ActionUnknown
	}
	_ = f.save("receipt", receipt.ID, receipt)
	_ = f.save("action", action.ID, action)
	f.event("settle", map[string]any{"action_id": action.ID, "outcome": outcome, "correction": true})
	return receipt, nil
}

func (f *Factory) LateProof(actionID string, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	return f.correctReceipt(action, outcome, proof)
}

func (f *Factory) WithdrawAction(actionID string) map[string]any {
	action, err := f.getAction(actionID)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	if action.State == model.ActionProposed || action.State == model.ActionAuthorized {
		action.State = model.ActionVoid
		if action.AuthorizationID != "" {
			if raw, _ := f.Store.Get("authorization", action.AuthorizationID); raw != nil {
				auth, _ := decode[model.Authorization](raw)
				auth.Void = true
				auth.VoidReason = "withdrawn before sending"
				_ = f.save("authorization", auth.ID, auth)
			}
		}
		_ = f.save("action", action.ID, action)
		return map[string]any{"void": true, "too_late": false}
	}
	return map[string]any{"void": false, "too_late": true, "offer_undo": action.Reversibility != model.Irreversible, "reason": "withdrawal works until the moment of sending"}
}

func parseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		t, _ = time.Parse(time.RFC3339, v)
	}
	return t
}
