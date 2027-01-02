package actions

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

func readTargetState(ctx context.Context, tgt target.Target) (map[string]any, error) {
	if reader, ok := tgt.(target.ContextReader); ok {
		return reader.ReadStateContext(ctx)
	}
	return tgt.ReadState()
}

func lookupTarget(ctx context.Context, tgt target.Target, key string) *target.SendResult {
	if lookup, ok := tgt.(target.ContextLookup); ok {
		return lookup.LookupContext(ctx, key)
	}
	return tgt.Lookup(key)
}

func targetRemembers(ctx context.Context, tgt target.Target, key string) bool {
	if lookup, ok := tgt.(target.ContextLookup); ok {
		return lookup.RemembersContext(ctx, key)
	}
	return tgt.Remembers(key)
}

func (s *Service) Preview(caseID, targetName string, content, reliedOn map[string]any, rev model.Reversibility, lessonIDs []string, undoOf string) (model.Action, model.Preview, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	dec, err := s.requireMatchingAcceptedDecision(c, d, content)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.RefusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, false); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	tgt := s.Host.TargetFor(targetName)
	if tgt == nil && s.Host.PracticeDomain(d) {
		tgt = missingPracticeTarget{name: targetName}
	}
	if tgt == nil {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "unknown target "+targetName)
	}
	warning := ""
	if _, err := readTargetState(s.Host.CallContext(c.ID), tgt); err != nil {
		if d.RequireTargetStateForPreview {
			return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "the target's current state cannot be read and the domain requires it")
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
	if s.Host.PracticeDomain(d) {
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
		Key: ids.New("key"), Reversibility: rev, State: model.ActionProposed, LessonIDs: lessonIDs, CreatedAt: s.Host.Clock().NowISO(), UndoOf: undoOf,
	}
	s.Host.AttachFindingToAction(d, &action)
	preview := model.Preview{
		ID: ids.New("prv"), ActionID: action.ID, ExactContent: content, Reach: "target " + targetName,
		Reversibility: rev, TargetCanEnforceConditions: tgt.Capabilities().ConditionalOnFacts, Warning: warning,
		CreatedAt: s.Host.Clock().NowISO(), ContentHash: hash,
	}
	action.PreviewID = preview.ID
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.Save("preview", preview.ID, preview); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	s.Host.Event("preview", map[string]any{"action_id": action.ID, "preview_id": preview.ID})
	return action, preview, nil
}

func (s *Service) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	raw, err := s.Host.Store().Get("preview", previewID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", "unknown preview")
	}
	preview, err := decode[model.Preview](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	action, err := s.Host.GetAction(preview.ActionID)
	if err != nil {
		return model.Authorization{}, err
	}
	if err := authorizable(action); err != nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", err.Error())
	}
	c, err := s.Host.GetCase(action.CaseID)
	if err != nil {
		return model.Authorization{}, err
	}
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Authorization{}, err
	}
	dec, err := s.requireMatchingAcceptedDecision(c, d, action.Content)
	if err != nil {
		return model.Authorization{}, err
	}
	if err := s.Host.RefusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, false); err != nil {
		return model.Authorization{}, err
	}
	needsSecond := action.Reversibility != model.RestoredExactly && d.HighRiskRequiresTwoPeople
	if needsSecond && secondActor != "" {
		return model.Authorization{}, s.Host.Refuse("Authorize", "a second actor must cosign; Authorize cannot accept an unverified second_actor")
	}
	if standingID != "" {
		perm, err := s.Host.GetPermission(standingID)
		if err != nil {
			return model.Authorization{}, err
		}
		if err := s.Host.AssertPermission(perm, d, c, "act", actionAmount(action.Content)); err != nil {
			return model.Authorization{}, s.Host.Refuse("Authorize", err.Error())
		}
	} else {
		person, err := s.Host.Person(actorID)
		if err != nil {
			return model.Authorization{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Authorization{}, s.Host.Refuse("Authorize", "the person or standing permission does not cover it")
		}
	}
	if hours == 0 {
		hours = 1
	}
	auth := model.Authorization{
		ID: ids.New("auth"), ActionID: action.ID, PreviewID: preview.ID, ContentHash: preview.ContentHash,
		ActorID: actorID, StandingPermissionID: standingID, ExpiresAt: clock.Format(s.Host.Clock().Now().Add(time.Duration(hours * float64(time.Hour))).UTC()),
		CreatedAt: s.Host.Clock().NowISO(), Status: "authorized",
	}
	if needsSecond {
		auth.Status = "pending_second_approval"
	}
	// The state is read again under a lock, so one action never gets two
	// authorizations and a sent action never becomes sendable again.
	var refused error
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		refused = nil
		fresh, err := s.Host.Store().LockAction(tx, action.ID)
		if err != nil {
			return err
		}
		if refused = authorizable(fresh); refused != nil {
			return refused
		}
		fresh.State = model.ActionAuthorized
		if needsSecond {
			fresh.State = model.ActionPendingSecondApproval
		}
		fresh.AuthorizationID = auth.ID
		if standingID != "" {
			fresh.StandingPermissionID = standingID
		}
		if err := s.Host.Store().PutTx(tx, "authorization", auth.ID, auth); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "action", fresh.ID, fresh)
	})
	if refused != nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", refused.Error())
	}
	if err != nil {
		return model.Authorization{}, err
	}
	s.Host.Event("authorize", map[string]any{"authorization_id": auth.ID, "action_id": action.ID})
	return auth, nil
}

// authorizable refuses an action that somebody flagged or that has already moved
// past the proposal. Sending again takes a new preview.
func authorizable(action model.Action) error {
	if action.Flagged {
		return fmt.Errorf("%s", first(action.FlagReason, "action is flagged"))
	}
	if action.State != model.ActionProposed {
		return fmt.Errorf("only a proposed action can be authorized, and this one is %s; preview it again to send it", action.State)
	}
	return nil
}

// sendable refuses an action that is not waiting to be sent.
func sendable(action model.Action) error {
	switch action.State {
	case model.ActionAuthorized:
		if action.AuthorizationID != "" {
			return nil
		}
		return fmt.Errorf("no authorization")
	case model.ActionProposed, model.ActionPendingSecondApproval:
		return fmt.Errorf("no authorization")
	default:
		return fmt.Errorf("authorization is void or already used; the action is %s", action.State)
	}
}

func (s *Service) Cosign(authID, actorID string) (model.Authorization, error) {
	raw, err := s.Host.Store().Get("authorization", authID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", "unknown authorization")
	}
	auth, err := decode[model.Authorization](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	if auth.Void || auth.Used {
		return model.Authorization{}, s.Host.Refuse("Authorize", "authorization is no longer pending")
	}
	if auth.Status != "pending_second_approval" {
		return model.Authorization{}, s.Host.Refuse("Authorize", "authorization is not waiting for a second person")
	}
	if actorID == "" || actorID == auth.ActorID {
		return model.Authorization{}, s.Host.Refuse("Authorize", "a distinct second person must cosign")
	}
	action, err := s.Host.GetAction(auth.ActionID)
	if err != nil {
		return model.Authorization{}, err
	}
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Authorization{}, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.Authorization{}, err
	}
	if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
		return model.Authorization{}, s.Host.Refuse("Authorize", "the person or standing permission does not cover it")
	}
	var refused error
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		refused = nil
		fresh, err := s.Host.Store().LockAction(tx, action.ID)
		if err != nil {
			return err
		}
		current, err := s.Host.Store().GetTxForUpdate(tx, "authorization", auth.ID)
		if err != nil {
			return err
		}
		if auth, err = decode[model.Authorization](current); err != nil {
			return err
		}
		if fresh.State != model.ActionPendingSecondApproval || fresh.AuthorizationID != auth.ID || auth.Void || auth.Used || auth.Status != "pending_second_approval" {
			refused = fmt.Errorf("authorization is no longer pending")
			return refused
		}
		auth.SecondActorID = actorID
		auth.Status = "authorized"
		fresh.State = model.ActionAuthorized
		if err := s.Host.Store().PutTx(tx, "authorization", auth.ID, auth); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "action", fresh.ID, fresh)
	})
	if refused != nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", refused.Error())
	}
	if err != nil {
		return model.Authorization{}, err
	}
	s.Host.Event("authorize_cosign", map[string]any{"authorization_id": auth.ID, "action_id": action.ID, "actor_id": actorID})
	return auth, nil
}

func (s *Service) Execute(actionID string, content map[string]any) (model.Receipt, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if err := sendable(action); err != nil {
		return model.Receipt{}, s.Host.Refuse("Execute", err.Error())
	}
	c, err := s.Host.GetCase(action.CaseID)
	if err != nil {
		return model.Receipt{}, err
	}
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Receipt{}, err
	}
	send := content
	if send == nil {
		send = action.Content
	}
	dec, err := s.requireMatchingAcceptedDecision(c, d, send)
	if err != nil {
		return model.Receipt{}, err
	}
	if err := s.Host.RefusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, true); err != nil {
		return model.Receipt{}, err
	}
	if c.Tainted && d.TaintPolicy.RequireApproval && dec.ActorKind != "person" {
		return model.Receipt{}, s.Host.Refuse("Execute", "tainted run requires a recorded human approval")
	}
	if d.Arbiter.ColdVerifier && dec.ActorKind == "standing_permission" {
		prop, propErr := s.Host.LatestProposal(c.ID)
		if propErr != nil {
			return model.Receipt{}, propErr
		}
		if err := s.Host.ColdVerifierBlocksAction(d, prop, true); err != nil {
			return model.Receipt{}, err
		}
	}
	if err := s.Host.DestructiveExecuteGate(c, d, action, send); err != nil {
		return model.Receipt{}, err
	}
	if err := s.Host.GateCriticForExecute(c, d, action, send); err != nil {
		return model.Receipt{}, err
	}
	raw, err := s.Host.Store().Get("authorization", action.AuthorizationID)
	if err != nil {
		return model.Receipt{}, err
	}
	if raw == nil {
		return model.Receipt{}, s.Host.Refuse("Execute", "no authorization")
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
		return model.Receipt{}, s.Host.Refuse("Execute", "content differs from what was authorized")
	}
	if auth.Status == "pending_second_approval" {
		return model.Receipt{}, s.Host.Refuse("Execute", "second approval is required")
	}
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil && !s.Host.PracticeDomain(d) {
		return model.Receipt{}, s.Host.Refuse("Execute", "no action target is configured for "+action.Target+"; the approval was not used")
	}
	if tgt == nil && s.Host.PracticeDomain(d) {
		tgt = missingPracticeTarget{name: action.Target}
	}
	current := map[string]any{}
	if state, err := readTargetState(s.Host.CallContext(c.ID), tgt); err == nil {
		current = state
	}
	action.PriorState = cloneMap(current)
	action.SupportsUndo = targetSupportsUndo(tgt)
	s.Host.RecordActionBaseline(d, &action)
	for fact, expected := range action.ReliedOn {
		if fmt.Sprint(current[fact]) != fmt.Sprint(expected) {
			if _, err := s.Host.Store().VoidUnsentAction(action.ID, "relied-on facts changed"); err != nil {
				return model.Receipt{}, err
			}
			return model.Receipt{}, s.Host.Refuse("Execute", "relied-on facts differ from what was authorized")
		}
	}
	if err := s.Host.GateOutcomeAutonomyExecute(d, action); err != nil {
		return model.Receipt{}, err
	}
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		fresh, err := s.Host.Store().LockAction(tx, action.ID)
		if err != nil {
			return err
		}
		if err := sendable(fresh); err != nil {
			return err
		}
		if fresh.AuthorizationID != auth.ID {
			return fmt.Errorf("the action was authorized again")
		}
		action.Flagged, action.FlagReason = fresh.Flagged, fresh.FlagReason
		if _, err := s.Host.Store().UseAuthorization(tx, auth.ID, hash, s.Host.Clock().NowISO()); err != nil {
			return err
		}
		if action.StandingPermissionID != "" {
			if _, err := s.Host.Store().ConsumeStanding(tx, action.StandingPermissionID, actionAmount(send), s.Host.Clock().NowISO()); err != nil {
				return err
			}
		}
		if err := s.Host.ReserveOutcomeAutonomySlotTx(tx, d, action); err != nil {
			return err
		}
		if s.Host.PracticeDomain(d) {
			action.State = model.ActionShadowed
			action.Shadow = true
		} else {
			action.State = model.ActionSent
		}
		action.SentAt = s.Host.Clock().NowISO()
		return s.Host.Store().PutTx(tx, "action", action.ID, action)
	})
	if err != nil {
		return model.Receipt{}, s.Host.Refuse("Execute", err.Error())
	}
	if s.Host.PracticeDomain(d) {
		return s.Host.ExecuteShadow(action, d, send)
	}
	result := sendTarget(s.Host.CallContext(c.ID), tgt, action.Key, send, action.ReliedOn)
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
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: outcome, Proof: proof, RecordedAt: s.Host.Clock().NowISO()}
	if err := s.Host.Save("receipt", receipt.ID, receipt); err != nil {
		return s.recoverDispatchedUnknown(action, "receipt save failed after dispatch: "+err.Error())
	}
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return s.recoverDispatchedUnknown(action, "action save failed after dispatch: "+err.Error())
	}
	if outcomeAutonomyOn(d) && action.State == model.ActionConfirmed {
		if err := s.Host.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "execute", FindingID: action.FindingID, FindingType: action.FindingType, ActionID: action.ID,
			Detail: map[string]any{"target": action.Target, "pre_metric": action.PreMetric},
		}); err != nil {
			return receipt, err
		}
	}
	if outcome == model.ReceiptUnknown {
		c, _ := s.Host.GetCase(action.CaseID)
		if _, err := s.Host.SetCondition(c, model.CaseWaitingForOutside, ""); err != nil {
			return receipt, err
		}
	}
	s.Host.Event("execute", map[string]any{"action_id": action.ID, "outcome": outcome})
	if action.State == model.ActionConfirmed {
		_ = s.autoVerify(action)
		if c, err := s.Host.GetCase(action.CaseID); err == nil {
			if d, dErr := s.Host.GetDomain(c.DomainID); dErr == nil {
				if prop, pErr := s.Host.GetProposal(c.ProposalID); pErr == nil {
					if dec, decErr := s.Host.DecisionForProposal(prop.ID); decErr == nil {
						_ = s.Host.SpawnDownstream(c, d, prop, dec, "delivered")
					}
				}
			}
		}
	}
	return receipt, nil
}

func (s *Service) recoverDispatchedUnknown(action model.Action, reason string) (model.Receipt, error) {
	action.State = model.ActionUnknown
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: reason, RecordedAt: s.Host.Clock().NowISO()}
	_ = s.Host.Save("action", action.ID, action)
	_ = s.Host.Save("receipt", receipt.ID, receipt)
	if c, err := s.Host.GetCase(action.CaseID); err == nil {
		_, _ = s.Host.SetCondition(c, model.CaseWaitingForOutside, "")
	}
	s.Host.Event("execute", map[string]any{"action_id": action.ID, "outcome": model.ReceiptUnknown, "reason": reason})
	return receipt, fmt.Errorf("%s", reason)
}

func (s *Service) requireMatchingAcceptedDecision(c model.Case, d model.Domain, content map[string]any) (model.Decision, error) {
	if c.DecisionID == "" {
		return model.Decision{}, s.Host.Refuse("action", "an accepted decision is required before an outside action")
	}
	raw, err := s.Host.Store().Get("decision", c.DecisionID)
	if err != nil {
		return model.Decision{}, err
	}
	if raw == nil {
		return model.Decision{}, s.Host.Refuse("action", "an accepted decision is required before an outside action")
	}
	dec, err := decode[model.Decision](raw)
	if err != nil {
		return model.Decision{}, err
	}
	if dec.Reopened || dec.Verdict != "accept" {
		return model.Decision{}, s.Host.Refuse("action", "an accepted decision is required before an outside action")
	}
	if c.Condition != model.CaseCompleted {
		return model.Decision{}, s.Host.Refuse("action", "an accepted decision is required before an outside action")
	}
	confirmed := dec.ConfirmedAnswer
	if confirmed == nil {
		return model.Decision{}, s.Host.Refuse("action", "the accepted decision has no confirmed answer")
	}
	if !actionMatchesDecision(content, confirmed, d) {
		return model.Decision{}, s.Host.Refuse("action", "the proposed action does not match the accepted decision")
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

func (s *Service) SettleAs(actorID, actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	if actorID != "" {
		action, err := s.Host.GetAction(actionID)
		if err != nil {
			return model.Receipt{}, err
		}
		d, err := s.Host.GetDomain(action.DomainID)
		if err != nil {
			return model.Receipt{}, err
		}
		person, err := s.Host.Person(actorID)
		if err != nil {
			return model.Receipt{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Receipt{}, s.Host.Refuse("Settle", "the person does not cover settle")
		}
	}
	return s.settleAction(actorID, actionID, personOutcome, true)
}

func (s *Service) Settle(actionID string, personOutcome *model.ReceiptOutcome) (model.Receipt, error) {
	return s.settleAction("", actionID, personOutcome, false)
}

func (s *Service) settleAction(actorID, actionID string, personOutcome *model.ReceiptOutcome, requireActor bool) (model.Receipt, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if requireActor {
		d, err := s.Host.GetDomain(action.DomainID)
		if err != nil {
			return model.Receipt{}, err
		}
		person, err := s.Host.Person(actorID)
		if err != nil {
			return model.Receipt{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Receipt{}, s.Host.Refuse("Settle", "the person does not cover settle")
		}
	}
	if action.State != model.ActionUnknown {
		return model.Receipt{}, s.Host.Refuse("Settle", "only an unknown receipt is settled")
	}
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil {
		return model.Receipt{}, s.Host.Refuse("Settle", "unknown target")
	}
	ctx := s.Host.CallContext(action.CaseID)
	if tgt.Capabilities().RemembersKey && targetRemembers(ctx, tgt, action.Key) {
		result := sendTarget(ctx, tgt, action.Key, action.Content, action.ReliedOn)
		if result.Applied != nil && *result.Applied {
			return s.confirmSettled(action, result.Proof)
		}
		if result.Applied != nil && !*result.Applied {
			return s.correctReceipt(action, model.ReceiptDidNotHappen, result.Proof)
		}
		return s.latestReceipt(action.ID)
	}
	if tgt.Capabilities().CanLookup {
		found := lookupTarget(ctx, tgt, action.Key)
		if found != nil && found.Applied != nil && *found.Applied {
			return s.confirmSettled(action, found.Proof)
		}
		sentAt := action.SentAt
		if sentAt == "" {
			sentAt = action.CreatedAt
		}
		waited := s.Host.Clock().Now().Sub(parseTime(sentAt)).Seconds()
		if found == nil && waited >= tgt.Capabilities().LongestDelaySeconds {
			return s.correctReceipt(action, model.ReceiptDidNotHappen, "not found after longest delay")
		}
		if found != nil && found.Applied == nil && waited < tgt.Capabilities().LongestDelaySeconds {
			return model.Receipt{}, s.Host.Refuse("Settle", "not found counts only after the target's longest possible delay")
		}
		if found != nil && found.Proof == "not found" && waited >= tgt.Capabilities().LongestDelaySeconds {
			return s.correctReceipt(action, model.ReceiptDidNotHappen, "not found after longest delay")
		}
	}
	if personOutcome == nil {
		return model.Receipt{}, s.Host.Refuse("Settle", "the target supports neither repeats nor lookups; a person must settle unknown")
	}
	if *personOutcome == model.ReceiptConfirmed {
		return s.confirmSettled(action, "person settled the unknown outcome")
	}
	return s.correctReceipt(action, *personOutcome, "person settled the unknown outcome")
}

func (s *Service) confirmSettled(action model.Action, proof string) (model.Receipt, error) {
	receipt, err := s.correctReceipt(action, model.ReceiptConfirmed, proof)
	if err != nil {
		return receipt, err
	}
	_ = s.autoVerify(action)
	if c, err := s.Host.GetCase(action.CaseID); err == nil {
		if c.Condition != model.CaseCompleted {
			_, _ = s.Host.SetCondition(c, model.CaseCompleted, "")
		}
		if d, dErr := s.Host.GetDomain(c.DomainID); dErr == nil {
			if prop, pErr := s.Host.GetProposal(c.ProposalID); pErr == nil {
				if dec, decErr := s.Host.DecisionForProposal(prop.ID); decErr == nil {
					_ = s.Host.SpawnDownstream(c, d, prop, dec, "delivered")
				}
			}
		}
	}
	return receipt, nil
}

func (s *Service) latestReceipt(actionID string) (model.Receipt, error) {
	all, err := s.Host.Store().Find("receipt", "action_id", actionID)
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

func (s *Service) correctReceipt(action model.Action, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	prev, err := s.latestReceipt(action.ID)
	corr := ""
	if err == nil {
		corr = prev.ID
	}
	receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: outcome, Proof: proof, RecordedAt: s.Host.Clock().NowISO(), CorrectionOf: corr}
	switch outcome {
	case model.ReceiptConfirmed:
		action.State = model.ActionConfirmed
	case model.ReceiptDidNotHappen:
		action.State = model.ActionDidNotHappen
	default:
		action.State = model.ActionUnknown
	}
	if err := s.Host.Save("receipt", receipt.ID, receipt); err != nil {
		return model.Receipt{}, err
	}
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Receipt{}, err
	}
	if outcome == model.ReceiptDidNotHappen {
		_ = s.releaseInterventionProposal(action.ID)
	}
	s.Host.Event("settle", map[string]any{"action_id": action.ID, "outcome": outcome, "correction": true})
	return receipt, nil
}

func (s *Service) LateProof(actionID string, outcome model.ReceiptOutcome, proof string) (model.Receipt, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if outcome == model.ReceiptConfirmed {
		return s.confirmSettled(action, proof)
	}
	return s.correctReceipt(action, outcome, proof)
}

func (s *Service) WithdrawAction(actionID string) map[string]any {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	voided, err := s.Host.Store().VoidUnsentAction(action.ID, "withdrawn before sending")
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	if voided {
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
