package engine

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func sendTarget(ctx context.Context, tgt target.Target, key string, content, reliedOn map[string]any) target.SendResult {
	if sender, ok := tgt.(target.ContextSender); ok {
		return sender.SendContext(ctx, key, content, reliedOn)
	}
	return tgt.Send(key, content, reliedOn)
}

func (f *Factory) Preview(caseID, targetName string, content, reliedOn map[string]any, rev model.Reversibility, lessonIDs []string, undoOf string) (model.Action, model.Preview, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	dec, err := f.requireMatchingAcceptedDecision(c, d, content)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := f.refusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, false); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	tgt := f.targetFor(targetName)
	if tgt == nil && f.practiceDomain(d) {
		tgt = missingPracticeTarget{name: targetName}
	}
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
	if f.practiceDomain(d) {
		extra := "practice mode: execute will record a shadow delivery and will not send"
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
	f.attachFindingToAction(d, &action)
	preview := model.Preview{
		ID: ids.New("prv"), ActionID: action.ID, ExactContent: content, Reach: "target " + targetName,
		Reversibility: rev, TargetCanEnforceConditions: tgt.Capabilities().ConditionalOnFacts, Warning: warning,
		CreatedAt: f.Clock.NowISO(), ContentHash: hash,
	}
	action.PreviewID = preview.ID
	if err := f.save("action", action.ID, action); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := f.save("preview", preview.ID, preview); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	f.event("preview", map[string]any{"action_id": action.ID, "preview_id": preview.ID})
	return action, preview, nil
}

func (f *Factory) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	raw, err := f.Store.Get("preview", previewID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, f.refuse("Authorize", "unknown preview")
	}
	preview, err := decode[model.Preview](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	action, err := f.getAction(preview.ActionID)
	if err != nil {
		return model.Authorization{}, err
	}
	c, err := f.getCase(action.CaseID)
	if err != nil {
		return model.Authorization{}, err
	}
	d, err := f.getDomain(action.DomainID)
	if err != nil {
		return model.Authorization{}, err
	}
	dec, err := f.requireMatchingAcceptedDecision(c, d, action.Content)
	if err != nil {
		return model.Authorization{}, err
	}
	if err := f.refusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, false); err != nil {
		return model.Authorization{}, err
	}
	if action.Flagged {
		return model.Authorization{}, f.refuse("Authorize", first(action.FlagReason, "action is flagged"))
	}
	needsSecond := action.Reversibility != model.RestoredExactly && d.HighRiskRequiresTwoPeople
	if needsSecond && secondActor != "" {
		return model.Authorization{}, f.refuse("Authorize", "a second actor must cosign; Authorize cannot accept an unverified second_actor")
	}
	if standingID != "" {
		perm, err := f.getPermission(standingID)
		if err != nil {
			return model.Authorization{}, err
		}
		if err := f.assertPermission(perm, d, c, "act", actionAmount(action.Content)); err != nil {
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
		ActorID: actorID, StandingPermissionID: standingID, ExpiresAt: clock.Format(f.Clock.Now().Add(time.Duration(hours * float64(time.Hour))).UTC()),
		CreatedAt: f.Clock.NowISO(), Status: "authorized",
	}
	if needsSecond {
		auth.Status = "pending_second_approval"
		action.State = model.ActionPendingSecondApproval
	} else {
		action.State = model.ActionAuthorized
	}
	action.AuthorizationID = auth.ID
	if err := f.save("authorization", auth.ID, auth); err != nil {
		return model.Authorization{}, err
	}
	if err := f.save("action", action.ID, action); err != nil {
		return model.Authorization{}, err
	}
	f.event("authorize", map[string]any{"authorization_id": auth.ID, "action_id": action.ID})
	return auth, nil
}

func (f *Factory) Cosign(authID, actorID string) (model.Authorization, error) {
	raw, err := f.Store.Get("authorization", authID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, f.refuse("Authorize", "unknown authorization")
	}
	auth, err := decode[model.Authorization](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	if auth.Void || auth.Used {
		return model.Authorization{}, f.refuse("Authorize", "authorization is no longer pending")
	}
	if auth.Status != "pending_second_approval" {
		return model.Authorization{}, f.refuse("Authorize", "authorization is not waiting for a second person")
	}
	if actorID == "" || actorID == auth.ActorID {
		return model.Authorization{}, f.refuse("Authorize", "a distinct second person must cosign")
	}
	action, err := f.getAction(auth.ActionID)
	if err != nil {
		return model.Authorization{}, err
	}
	d, err := f.getDomain(action.DomainID)
	if err != nil {
		return model.Authorization{}, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.Authorization{}, err
	}
	if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
		return model.Authorization{}, f.refuse("Authorize", "the person or standing permission does not cover it")
	}
	auth.SecondActorID = actorID
	auth.Status = "authorized"
	action.State = model.ActionAuthorized
	if err := f.save("authorization", auth.ID, auth); err != nil {
		return model.Authorization{}, err
	}
	if err := f.save("action", action.ID, action); err != nil {
		return model.Authorization{}, err
	}
	f.event("authorize_cosign", map[string]any{"authorization_id": auth.ID, "action_id": action.ID, "actor_id": actorID})
	return auth, nil
}

func (f *Factory) Execute(actionID string, content map[string]any) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	c, err := f.getCase(action.CaseID)
	if err != nil {
		return model.Receipt{}, err
	}
	d, err := f.getDomain(action.DomainID)
	if err != nil {
		return model.Receipt{}, err
	}
	send := content
	if send == nil {
		send = action.Content
	}
	dec, err := f.requireMatchingAcceptedDecision(c, d, send)
	if err != nil {
		return model.Receipt{}, err
	}
	if err := f.refusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, true); err != nil {
		return model.Receipt{}, err
	}
	if c.Tainted && d.TaintPolicy.RequireApproval && dec.ID == "" {
		return model.Receipt{}, f.refuse("Execute", "tainted run requires a recorded human approval")
	}
	if d.Arbiter.ColdVerifier && dec.ActorKind == "standing_permission" {
		prop, propErr := f.latestProposal(c.ID)
		if propErr != nil {
			return model.Receipt{}, propErr
		}
		if err := f.coldVerifierBlocksAction(d, prop, true); err != nil {
			return model.Receipt{}, err
		}
	}
	if err := f.destructiveExecuteGate(c, d, action, send); err != nil {
		return model.Receipt{}, err
	}
	if err := f.gateCriticForExecute(c, d, action, send); err != nil {
		return model.Receipt{}, err
	}
	if action.AuthorizationID == "" || action.State == model.ActionPendingSecondApproval {
		return model.Receipt{}, f.refuse("Execute", "no authorization")
	}
	raw, err := f.Store.Get("authorization", action.AuthorizationID)
	if err != nil {
		return model.Receipt{}, err
	}
	if raw == nil {
		return model.Receipt{}, f.refuse("Execute", "no authorization")
	}
	auth, err := decode[model.Authorization](raw)
	if err != nil {
		return model.Receipt{}, err
	}
	hash, err := canonical.Hash(send)
	if err != nil {
		return model.Receipt{}, err
	}
	if hash != auth.ContentHash {
		return model.Receipt{}, f.refuse("Execute", "content differs from what was authorized")
	}
	if auth.Status == "pending_second_approval" {
		return model.Receipt{}, f.refuse("Execute", "second approval is required")
	}
	tgt := f.targetFor(action.Target)
	if tgt == nil && !f.practiceDomain(d) {
		return model.Receipt{}, f.refuse("Execute", "no action target is configured for "+action.Target+"; the approval was not used")
	}
	if tgt == nil && f.practiceDomain(d) {
		tgt = missingPracticeTarget{name: action.Target}
	}
	current := map[string]any{}
	if state, err := tgt.ReadState(); err == nil {
		current = state
	}
	action.PriorState = cloneMap(current)
	action.SupportsUndo = targetSupportsUndo(tgt)
	f.recordActionBaseline(d, &action)
	for fact, expected := range action.ReliedOn {
		if fmt.Sprint(current[fact]) != fmt.Sprint(expected) {
			auth.Void = true
			auth.VoidReason = "relied-on facts changed"
			action.State = model.ActionVoid
			if err := f.save("authorization", auth.ID, auth); err != nil {
				return model.Receipt{}, err
			}
			if err := f.save("action", action.ID, action); err != nil {
				return model.Receipt{}, err
			}
			return model.Receipt{}, f.refuse("Execute", "relied-on facts differ from what was authorized")
		}
	}
	if err := f.gateOutcomeAutonomyExecute(d, action); err != nil {
		return model.Receipt{}, err
	}
	err = f.Store.Tx(func(tx *sql.Tx) error {
		fresh, err := f.Store.UseAuthorization(tx, auth.ID, hash, f.Clock.NowISO())
		if err != nil {
			return err
		}
		_ = fresh
		if action.StandingPermissionID != "" {
			if _, err := f.Store.ConsumeStanding(tx, action.StandingPermissionID, actionAmount(send), f.Clock.NowISO()); err != nil {
				return err
			}
		}
		if err := f.reserveOutcomeAutonomySlotTx(tx, d, action); err != nil {
			return err
		}
		if f.practiceDomain(d) {
			action.State = model.ActionShadowed
			action.Shadow = true
		} else {
			action.State = model.ActionSent
		}
		action.SentAt = f.Clock.NowISO()
		return f.Store.PutTx(tx, "action", action.ID, action)
	})
	if err != nil {
		return model.Receipt{}, f.refuse("Execute", err.Error())
	}
	if f.practiceDomain(d) {
		return f.executeShadow(action, d, send)
	}
	result := sendTarget(f.callContext(c.ID), tgt, action.Key, send, action.ReliedOn)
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
	if err := f.save("receipt", receipt.ID, receipt); err != nil {
		return f.recoverDispatchedUnknown(action, "receipt save failed after dispatch: "+err.Error())
	}
	if err := f.save("action", action.ID, action); err != nil {
		return f.recoverDispatchedUnknown(action, "action save failed after dispatch: "+err.Error())
	}
	if outcomeAutonomyOn(d) && action.State == model.ActionConfirmed {
		if err := f.chargeOutcomeLoop(d, normalizeOutcomeAutonomy(d.OutcomeAutonomy).ActionCostUSD); err != nil {
			return receipt, err
		}
		if err := f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "execute", FindingID: action.FindingID, FindingType: action.FindingType, ActionID: action.ID,
			Detail: map[string]any{"target": action.Target, "pre_metric": action.PreMetric},
		}); err != nil {
			return receipt, err
		}
	}
	if outcome == model.ReceiptUnknown {
		c, _ := f.getCase(action.CaseID)
		if _, err := f.setCondition(c, model.CaseWaitingForOutside, ""); err != nil {
			return receipt, err
		}
	}
	f.event("execute", map[string]any{"action_id": action.ID, "outcome": outcome})
	if action.State == model.ActionConfirmed {
		_ = f.autoVerify(action)
		if c, err := f.getCase(action.CaseID); err == nil {
			if d, dErr := f.getDomain(c.DomainID); dErr == nil {
				if prop, pErr := f.getProposal(c.ProposalID); pErr == nil {
					if dec, decErr := f.decisionForProposal(prop.ID); decErr == nil {
						_ = f.spawnDownstream(c, d, prop, dec, "delivered")
					}
				}
			}
		}
	}
	return receipt, nil
}

func (f *Factory) recoverDispatchedUnknown(action model.Action, reason string) (model.Receipt, error) {
	action.State = model.ActionUnknown
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: reason, RecordedAt: f.Clock.NowISO()}
	_ = f.save("action", action.ID, action)
	_ = f.save("receipt", receipt.ID, receipt)
	if c, err := f.getCase(action.CaseID); err == nil {
		_, _ = f.setCondition(c, model.CaseWaitingForOutside, "")
	}
	f.event("execute", map[string]any{"action_id": action.ID, "outcome": model.ReceiptUnknown, "reason": reason})
	return receipt, fmt.Errorf("%s", reason)
}

func (f *Factory) requireMatchingAcceptedDecision(c model.Case, d model.Domain, content map[string]any) (model.Decision, error) {
	if c.DecisionID == "" {
		return model.Decision{}, f.refuse("action", "an accepted decision is required before an outside action")
	}
	raw, err := f.Store.Get("decision", c.DecisionID)
	if err != nil {
		return model.Decision{}, err
	}
	if raw == nil {
		return model.Decision{}, f.refuse("action", "an accepted decision is required before an outside action")
	}
	dec, err := decode[model.Decision](raw)
	if err != nil {
		return model.Decision{}, err
	}
	if dec.Reopened || dec.Verdict != "accept" {
		return model.Decision{}, f.refuse("action", "an accepted decision is required before an outside action")
	}
	if c.Condition != model.CaseCompleted {
		return model.Decision{}, f.refuse("action", "an accepted decision is required before an outside action")
	}
	confirmed := dec.ConfirmedAnswer
	if confirmed == nil {
		return model.Decision{}, f.refuse("action", "the accepted decision has no confirmed answer")
	}
	if !actionMatchesDecision(content, confirmed, d) {
		return model.Decision{}, f.refuse("action", "the proposed action does not match the accepted decision")
	}
	return dec, nil
}

func actionMatchesDecision(content map[string]any, confirmed any, d model.Domain) bool {
	if confirmedMap, ok := confirmed.(map[string]any); ok {
		return actionMatchesFieldMap(content, confirmedMap)
	}
	want := fmt.Sprint(confirmed)
	if want == "" || want == "<nil>" {
		return false
	}
	if content == nil {
		return false
	}
	matched := false
	for _, value := range content {
		got := fmt.Sprint(value)
		if contains(d.AllowedAnswers, got) && got != want {
			return false
		}
		if got == want {
			matched = true
		}
	}
	if answer, ok := content["answer"]; ok && fmt.Sprint(answer) != want {
		return false
	}
	return matched
}

func actionMatchesFieldMap(content, confirmed map[string]any) bool {
	if content == nil || len(confirmed) == 0 {
		return false
	}
	candidates := []map[string]any{content}
	if nested, ok := content["fields"].(map[string]any); ok {
		candidates = append(candidates, nested)
	}
	if nested, ok := content["answer"].(map[string]any); ok {
		candidates = append(candidates, nested)
	}
	for _, candidate := range candidates {
		matched := true
		for key, want := range confirmed {
			got, ok := candidate[key]
			if !ok || !scalarEqual(got, want) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func (f *Factory) SettleAs(actorID, actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	if actorID != "" {
		action, err := f.getAction(actionID)
		if err != nil {
			return model.Receipt{}, err
		}
		d, err := f.getDomain(action.DomainID)
		if err != nil {
			return model.Receipt{}, err
		}
		person, err := f.person(actorID)
		if err != nil {
			return model.Receipt{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Receipt{}, f.refuse("Settle", "the person does not cover settle")
		}
	}
	return f.settleAction(actorID, actionID, personOutcome, true)
}

func (f *Factory) Settle(actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	return f.settleAction("", actionID, personOutcome, false)
}

func (f *Factory) settleAction(actorID, actionID string, personOutcome *model.ReceiptOutcome, requireActor bool) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if requireActor {
		d, err := f.getDomain(action.DomainID)
		if err != nil {
			return model.Receipt{}, err
		}
		person, err := f.person(actorID)
		if err != nil {
			return model.Receipt{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Receipt{}, f.refuse("Settle", "the person does not cover settle")
		}
	}
	if action.State != model.ActionUnknown {
		return model.Receipt{}, f.refuse("Settle", "only an unknown receipt is settled")
	}
	tgt := f.targetFor(action.Target)
	if tgt == nil {
		return model.Receipt{}, f.refuse("Settle", "unknown target")
	}
	if tgt.Capabilities().RemembersKey && tgt.Remembers(action.Key) {
		result := tgt.Send(action.Key, action.Content, action.ReliedOn)
		if result.Applied != nil && *result.Applied {
			return f.confirmSettled(action, result.Proof)
		}
		if result.Applied != nil && !*result.Applied {
			return f.correctReceipt(action, model.ReceiptDidNotHappen, result.Proof)
		}
		return f.latestReceipt(action.ID)
	}
	if tgt.Capabilities().CanLookup {
		found := tgt.Lookup(action.Key)
		if found != nil && found.Applied != nil && *found.Applied {
			return f.confirmSettled(action, found.Proof)
		}
		sentAt := action.SentAt
		if sentAt == "" {
			sentAt = action.CreatedAt
		}
		waited := f.Clock.Now().Sub(parseTime(sentAt)).Seconds()
		if found == nil && waited >= tgt.Capabilities().LongestDelaySeconds {
			return f.correctReceipt(action, model.ReceiptDidNotHappen, "not found after longest delay")
		}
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
	if *personOutcome == model.ReceiptConfirmed {
		return f.confirmSettled(action, "person settled the unknown outcome")
	}
	return f.correctReceipt(action, *personOutcome, "person settled the unknown outcome")
}

func (f *Factory) confirmSettled(action model.Action, proof string) (model.Receipt, error) {
	receipt, err := f.correctReceipt(action, model.ReceiptConfirmed, proof)
	if err != nil {
		return receipt, err
	}
	_ = f.autoVerify(action)
	if c, err := f.getCase(action.CaseID); err == nil {
		if c.Condition != model.CaseCompleted {
			_, _ = f.setCondition(c, model.CaseCompleted, "")
		}
		if d, dErr := f.getDomain(c.DomainID); dErr == nil {
			if prop, pErr := f.getProposal(c.ProposalID); pErr == nil {
				if dec, decErr := f.decisionForProposal(prop.ID); decErr == nil {
					_ = f.spawnDownstream(c, d, prop, dec, "delivered")
				}
			}
		}
	}
	return receipt, nil
}

func (f *Factory) latestReceipt(actionID string) (model.Receipt, error) {
	all, err := f.Store.Find("receipt", "action_id", actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	var last model.Receipt
	found := false
	for _, raw := range all {
		decoded, err := decode[model.Receipt](raw)
		if err != nil {
			return model.Receipt{}, err
		}
		last = decoded
		found = true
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
	if err := f.save("receipt", receipt.ID, receipt); err != nil {
		return model.Receipt{}, err
	}
	if err := f.save("action", action.ID, action); err != nil {
		return model.Receipt{}, err
	}
	f.event("settle", map[string]any{"action_id": action.ID, "outcome": outcome, "correction": true})
	return receipt, nil
}

func (f *Factory) LateProof(actionID string, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	action, err := f.getAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if outcome == model.ReceiptConfirmed {
		return f.confirmSettled(action, proof)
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
			if raw, err := f.Store.Get("authorization", action.AuthorizationID); err != nil {
				return map[string]any{"error": err.Error()}
			} else if raw != nil {
				auth, err := decode[model.Authorization](raw)
				if err != nil {
					return map[string]any{"error": err.Error()}
				}
				auth.Void = true
				auth.VoidReason = "withdrawn before sending"
				if err := f.save("authorization", auth.ID, auth); err != nil {
					return map[string]any{"error": err.Error()}
				}
			}
		}
		if err := f.save("action", action.ID, action); err != nil {
			return map[string]any{"error": err.Error()}
		}
		return map[string]any{"void": true, "too_late": false}
	}
	return map[string]any{"void": false, "too_late": true, "offer_undo": action.Reversibility != model.Irreversible, "reason": "withdrawal works until the moment of sending"}
}

func parseTime(v string) time.Time {
	t, err := clock.Parse(v)
	if err != nil {
		return time.Time{}
	}
	return t
}
