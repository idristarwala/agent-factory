package actions

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

// InterventionRequest describes a finding-driven action that does not require a
// fabricated Case or accepted Decision.
type InterventionRequest struct {
	DomainID      string
	FindingID     string
	FindingType   string
	Target        string
	Content       map[string]any
	ReliedOn      map[string]any
	Reversibility model.Reversibility
	LessonIDs     []string
	Coordinator   *Coordinator
	Proposal      *InterventionProposal
	Context       map[string]any
}

// InterventionGate validates governance approval (autonomous arbiter, hybrid,
// or human_governed) immediately before executing a finding-driven action.
type InterventionGate func(d model.Domain, action model.Action, send map[string]any, savedContext map[string]any, hasHumanApproval bool) error

// isUnpinnedMutatingMCPTarget fails closed on MCP targets for finding-driven
// actions until #884 (domain egress policy + pinned manifest) is in place.
func isUnpinnedMutatingMCPTarget(tgt target.Target, targetName string) bool {
	if tgt != nil {
		typeName := strings.ToLower(fmt.Sprintf("%T", tgt))
		if strings.Contains(typeName, "mcp") {
			return true
		}
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetName)), "mcp:")
}

type storedFindingDetails struct {
	ID       string
	Kind     string
	Summary  string
	Scope    map[string]any
	Evidence []map[string]any
}

func (s *Service) lookupDomainFinding(domainID, findingID string) (storedFindingDetails, error) {
	// 1. Check submitted findings stored under records(kind='finding').
	raw, err := s.Host.Store().Get("finding", findingID)
	if err != nil {
		return storedFindingDetails{}, err
	}
	if raw != nil {
		fnd, err := decode[model.FindingSubmission](raw)
		if err != nil {
			return storedFindingDetails{}, err
		}
		if fnd.DomainID != domainID {
			return storedFindingDetails{}, s.Host.Refuse("Preview", "finding belongs to a different domain")
		}
		details := storedFindingDetails{
			ID:      fnd.ID,
			Kind:    first(fnd.Mechanism, fnd.Statement),
			Summary: strings.TrimSpace(fnd.Statement),
		}
		if strings.TrimSpace(fnd.Slice) != "" {
			details.Scope = map[string]any{"slice": fnd.Slice}
		}
		for _, ev := range fnd.Supporting {
			item := map[string]any{}
			if ev.Kind != "" {
				item["kind"] = ev.Kind
			}
			if ev.Ref != "" {
				item["ref"] = ev.Ref
			}
			if ev.CaseID != "" {
				item["case_id"] = ev.CaseID
			}
			if ev.Note != "" {
				item["note"] = ev.Note
			}
			if len(ev.Payload) > 0 {
				item["payload"] = ev.Payload
			}
			if len(item) > 0 {
				details.Evidence = append(details.Evidence, item)
			}
		}
		if len(fnd.VerifiedStatistics) > 0 {
			details.Evidence = append(details.Evidence, map[string]any{
				"kind":       "verified_statistics",
				"statistics": fnd.VerifiedStatistics,
			})
		}
		return details, nil
	}
	// 2. Check investigation_findings table by id.
	rows, err := s.Host.Store().ListFindings("")
	if err == nil {
		for _, fnd := range rows {
			if fnd.ID == findingID {
				if fnd.DomainID != domainID {
					return storedFindingDetails{}, s.Host.Refuse("Preview", "finding belongs to a different domain")
				}
				details := storedFindingDetails{
					ID:      fnd.ID,
					Kind:    first(fnd.Kind, fnd.Hypothesis),
					Summary: first(strings.TrimSpace(fnd.Hypothesis), strings.TrimSpace(fnd.Body)),
					Scope:   cloneMap(fnd.Slice),
				}
				for _, ref := range fnd.EvidenceRefs {
					if trimmed := strings.TrimSpace(ref); trimmed != "" {
						details.Evidence = append(details.Evidence, map[string]any{"ref": trimmed})
					}
				}
				if len(fnd.Statistics) > 0 {
					details.Evidence = append(details.Evidence, map[string]any{
						"kind":       "statistics",
						"statistics": fnd.Statistics,
					})
				}
				if len(details.Evidence) == 0 && strings.TrimSpace(fnd.Body) != "" {
					details.Evidence = append(details.Evidence, map[string]any{
						"kind": "finding_body",
						"body": strings.TrimSpace(fnd.Body),
					})
				}
				return details, nil
			}
		}
	}
	return storedFindingDetails{}, s.Host.Refuse("Preview", "unknown finding "+findingID)
}

func hasProposalScope(p *InterventionProposal) bool {
	if p == nil {
		return false
	}
	return len(p.Entities) > 0 || len(p.ResourceClaims) > 0 || len(p.PolicyEffects) > 0
}

// PreviewIntervention creates an Action and Preview for a finding-driven
// intervention without requiring a CaseID or accepted Decision.
func (s *Service) PreviewIntervention(req InterventionRequest) (model.Action, model.Preview, error) {
	if strings.TrimSpace(req.DomainID) == "" {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "domain_id is required")
	}
	if strings.TrimSpace(req.FindingID) == "" {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "finding_id is required")
	}
	d, err := s.Host.GetDomain(req.DomainID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	finding, err := s.lookupDomainFinding(d.ID, req.FindingID)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if req.Coordinator == nil {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "intervention coordinator is required")
	}
	if !hasProposalScope(req.Proposal) {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "intervention proposal scope (entities, resource_claims, or policy_effects) is required")
	}

	tgt := s.Host.TargetFor(req.Target)
	if tgt == nil && s.Host.PracticeDomain(d) {
		tgt = missingPracticeTarget{name: req.Target}
	}
	if tgt == nil {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "unknown target "+req.Target)
	}
	if isUnpinnedMutatingMCPTarget(tgt, req.Target) {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", "mutating MCP finding-driven actions are disabled until egress policy and manifest pinning (#884) are in place")
	}

	prop := *req.Proposal
	// Always assign a fresh proposal ID so a caller cannot collide with an
	// active proposal and bypass coordinator conflict checks.
	prop.ID = ids.New("intv")
	prop.DomainID = d.ID
	prop.FindingID = req.FindingID
	prop.Target = req.Target

	ok, found, evalErr := req.Coordinator.Evaluate(prop)
	if evalErr != nil {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", evalErr.Error())
	}
	if !ok {
		return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", fmt.Sprintf("intervention conflict: %s (%s)", found[0].Kind, found[0].Reason))
	}

	warning := ""
	if _, err := tgt.ReadState(); err != nil {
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
	if len(found) > 0 {
		extra := fmt.Sprintf("coordinator flagged %d non-blocking overlap(s)", len(found))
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

	hash, err := canonical.Hash(req.Content)
	if err != nil {
		return model.Action{}, model.Preview{}, err
	}
	rev := req.Reversibility
	if rev == "" {
		rev = model.RestoredExactly
	}
	findingType := first(req.FindingType, finding.Kind)
	action := model.Action{
		ID:            ids.New("act"),
		CaseID:        "",
		DomainID:      d.ID,
		Target:        req.Target,
		Content:       req.Content,
		ReliedOn:      req.ReliedOn,
		Key:           ids.New("key"),
		Reversibility: rev,
		State:         model.ActionProposed,
		LessonIDs:     req.LessonIDs,
		CreatedAt:     s.Host.Clock().NowISO(),
		FindingID:     req.FindingID,
		FindingType:   findingType,
	}
	preview := model.Preview{
		ID:                         ids.New("prv"),
		ActionID:                   action.ID,
		ExactContent:               req.Content,
		Reach:                      "target " + req.Target,
		Reversibility:              rev,
		TargetCanEnforceConditions: tgt.Capabilities().ConditionalOnFacts,
		Warning:                    warning,
		CreatedAt:                  s.Host.Clock().NowISO(),
		ContentHash:                hash,
	}
	action.PreviewID = preview.ID
	prop.ActionID = action.ID

	savedCtx := cloneMap(req.Context)
	if savedCtx == nil {
		savedCtx = map[string]any{}
	}
	savedCtx["finding_id"] = req.FindingID
	if findingType != "" {
		savedCtx["finding_type"] = findingType
	}
	if s, _ := savedCtx["summary"].(string); strings.TrimSpace(s) == "" && finding.Summary != "" {
		savedCtx["summary"] = finding.Summary
	}
	if savedCtx["scope"] == nil && len(finding.Scope) > 0 {
		savedCtx["scope"] = finding.Scope
	}
	if savedCtx["evidence"] == nil && len(finding.Evidence) > 0 {
		savedCtx["evidence"] = finding.Evidence
	}

	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.Save("preview", preview.ID, preview); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.Save("intervention_action_proposal", action.ID, prop); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.Save("intervention_action_context", action.ID, savedCtx); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	s.Host.Event("preview_intervention", map[string]any{
		"action_id":   action.ID,
		"preview_id":  preview.ID,
		"finding_id":  action.FindingID,
		"proposal_id": prop.ID,
		"target":      action.Target,
	})
	return action, preview, nil
}

// AuthorizeIntervention issues a single-use Authorization for a finding-driven
// preview without requiring a CaseID or accepted Decision.
func (s *Service) AuthorizeIntervention(previewID, actorID string, hours float64, autonomousArbiter bool) (model.Authorization, error) {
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
	if action.CaseID != "" {
		return model.Authorization{}, s.Host.Refuse("Authorize", "case-bound actions must use Authorize")
	}
	if action.FindingID == "" {
		return model.Authorization{}, s.Host.Refuse("Authorize", "finding_id is required on finding-driven actions")
	}

	// Only allow authorizing a proposed action, or re-authorizing an authorized
	// action whose prior authorization expired unused. Never re-authorize sent,
	// confirmed, undone, void, or did_not_happen actions.
	switch action.State {
	case model.ActionProposed:
		// ok
	case model.ActionAuthorized:
		if action.AuthorizationID == "" {
			return model.Authorization{}, s.Host.Refuse("Authorize", "action is already authorized")
		}
		prevRaw, err := s.Host.Store().Get("authorization", action.AuthorizationID)
		if err != nil {
			return model.Authorization{}, err
		}
		if prevRaw == nil {
			return model.Authorization{}, s.Host.Refuse("Authorize", "action is already authorized")
		}
		prevAuth, err := decode[model.Authorization](prevRaw)
		if err != nil {
			return model.Authorization{}, err
		}
		if prevAuth.Used || prevAuth.Void {
			return model.Authorization{}, s.Host.Refuse("Authorize", "prior authorization was already used or voided")
		}
		exp := parseTime(prevAuth.ExpiresAt)
		if exp.IsZero() || exp.After(s.Host.Clock().Now().UTC()) {
			return model.Authorization{}, s.Host.Refuse("Authorize", "action already has an unexpired authorization")
		}
	default:
		return model.Authorization{}, s.Host.Refuse("Authorize", fmt.Sprintf("cannot authorize action in state %s", action.State))
	}

	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Authorization{}, err
	}
	if action.Flagged {
		return model.Authorization{}, s.Host.Refuse("Authorize", first(action.FlagReason, "action is flagged"))
	}

	mode := d.GovernanceMode
	if mode == "" {
		mode = model.GovernanceHumanGoverned
	}
	if autonomousArbiter {
		if mode == model.GovernanceHumanGoverned {
			return model.Authorization{}, s.Host.Refuse("Authorize", "human_governed mode requires a human actor to authorize interventions")
		}
		actorID = "arbiter"
	} else {
		person, err := s.Host.Person(actorID)
		if err != nil {
			return model.Authorization{}, err
		}
		if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
			return model.Authorization{}, s.Host.Refuse("Authorize", "the person does not have act or decide authority")
		}
	}

	needsSecond := !autonomousArbiter && action.Reversibility != model.RestoredExactly && d.HighRiskRequiresTwoPeople
	if hours <= 0 {
		hours = 1
	}
	auth := model.Authorization{
		ID:          ids.New("auth"),
		ActionID:    action.ID,
		PreviewID:   preview.ID,
		ContentHash: preview.ContentHash,
		ActorID:     actorID,
		ExpiresAt:   clock.Format(s.Host.Clock().Now().Add(time.Duration(hours * float64(time.Hour))).UTC()),
		CreatedAt:   s.Host.Clock().NowISO(),
		Status:      "authorized",
	}
	before := action.State
	if needsSecond {
		auth.Status = "pending_second_approval"
		action.State = model.ActionPendingSecondApproval
	} else {
		action.State = model.ActionAuthorized
	}
	previous := action.AuthorizationID
	action.AuthorizationID = auth.ID
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		raw, err := s.Host.Store().GetTxForUpdate(tx, "action", action.ID)
		if err != nil {
			return err
		}
		current, err := decode[model.Action](raw)
		if err != nil {
			return err
		}
		if current.State != before || current.AuthorizationID != previous {
			return fmt.Errorf("the action changed while it was being authorized")
		}
		if err := s.Host.Store().PutTx(tx, "authorization", auth.ID, auth); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "action", action.ID, action)
	})
	if err != nil {
		return model.Authorization{}, s.Host.Refuse("Authorize", err.Error())
	}
	s.Host.Event("authorize_intervention", map[string]any{
		"authorization_id": auth.ID,
		"action_id":        action.ID,
		"finding_id":       action.FindingID,
		"actor_id":         actorID,
	})
	return auth, nil
}

// ExecuteIntervention runs a finding-driven action through the critic, outcome
// autonomy gates, governance arbiter gate, atomic single-use authorization +
// coordinator commit + durable send intention boundary, target dispatch,
// receipt persistence, and automatic readback verification without fabricating
// a CaseID or Decision.
func (s *Service) ExecuteIntervention(actionID string, content map[string]any, coord *Coordinator, gate InterventionGate) (model.Receipt, error) {
	action, err := s.Host.GetAction(actionID)
	if err != nil {
		return model.Receipt{}, err
	}
	if action.CaseID != "" {
		return model.Receipt{}, s.Host.Refuse("Execute", "case-bound actions must use Execute")
	}
	if action.FindingID == "" {
		return model.Receipt{}, s.Host.Refuse("Execute", "finding_id is required on finding-driven actions")
	}
	if action.State != model.ActionAuthorized {
		return model.Receipt{}, s.Host.Refuse("Execute", fmt.Sprintf("action in state %s cannot be executed", action.State))
	}
	if coord == nil {
		return model.Receipt{}, s.Host.Refuse("Execute", "intervention coordinator is required")
	}
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Receipt{}, err
	}
	send := content
	if send == nil {
		send = action.Content
	}
	if action.AuthorizationID == "" {
		return model.Receipt{}, s.Host.Refuse("Execute", "no authorization")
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

	propRaw, err := s.Host.Store().Get("intervention_action_proposal", action.ID)
	if err != nil {
		return model.Receipt{}, err
	}
	if propRaw == nil {
		return model.Receipt{}, s.Host.Refuse("Execute", "missing coordinator proposal saved at preview")
	}
	prop, err := decode[InterventionProposal](propRaw)
	if err != nil {
		return model.Receipt{}, err
	}

	savedCtx, err := s.Host.Store().Get("intervention_action_context", action.ID)
	if err != nil {
		return model.Receipt{}, err
	}
	if savedCtx == nil {
		return model.Receipt{}, s.Host.Refuse("Execute", "missing intervention context saved at preview")
	}

	hasHumanApproval := auth.ActorID != "" && auth.ActorID != "arbiter"
	if gate != nil {
		if err := gate(d, action, send, savedCtx, hasHumanApproval); err != nil {
			return model.Receipt{}, err
		}
	} else if !hasHumanApproval {
		return model.Receipt{}, s.Host.Refuse("Execute", "autonomous intervention requires a governance arbiter gate")
	}

	if err := s.Host.GateCriticForExecute(model.Case{DomainID: d.ID}, d, action, send); err != nil {
		return model.Receipt{}, err
	}

	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil && !s.Host.PracticeDomain(d) {
		return model.Receipt{}, s.Host.Refuse("Execute", "no action target is configured for "+action.Target+"; the approval was not used")
	}
	if tgt == nil && s.Host.PracticeDomain(d) {
		tgt = missingPracticeTarget{name: action.Target}
	}
	if isUnpinnedMutatingMCPTarget(tgt, action.Target) {
		return model.Receipt{}, s.Host.Refuse("Execute", "mutating MCP finding-driven actions are disabled until egress policy and manifest pinning (#884) are in place")
	}

	current := map[string]any{}
	if state, err := tgt.ReadState(); err == nil {
		current = state
	}
	action.PriorState = cloneMap(current)
	action.SupportsUndo = targetSupportsUndo(tgt)
	s.Host.RecordActionBaseline(d, &action)
	for fact, expected := range action.ReliedOn {
		if fmt.Sprint(current[fact]) != fmt.Sprint(expected) {
			action.State = model.ActionVoid
			if _, err := s.Host.Store().UpdateAuthorization(auth.ID, func(tx *sql.Tx, auth *model.Authorization) error {
				if auth.Used {
					return fmt.Errorf("the authorization was already used")
				}
				auth.Void, auth.VoidReason = true, "relied-on facts changed"
				return s.Host.Store().PutTx(tx, "action", action.ID, action)
			}); err != nil {
				return model.Receipt{}, err
			}
			return model.Receipt{}, s.Host.Refuse("Execute", "relied-on facts differ from what was authorized")
		}
	}

	if err := s.Host.GateOutcomeAutonomyExecute(d, action); err != nil {
		return model.Receipt{}, err
	}

	// Atomic strict boundary: verify action state, commit coordinator claim,
	// consume single-use authorization, reserve outcome-autonomy slot, and record durable send intention.
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		freshRaw, getErr := s.Host.Store().GetTxForUpdate(tx, "action", action.ID)
		if getErr != nil {
			return getErr
		}
		if freshRaw == nil {
			return fmt.Errorf("unknown action %s", action.ID)
		}
		freshAct, decErr := decode[model.Action](freshRaw)
		if decErr != nil {
			return decErr
		}
		if freshAct.State != model.ActionAuthorized {
			return fmt.Errorf("action in state %s cannot be executed", freshAct.State)
		}
		if _, commitErr := coord.CommitTx(tx, &prop); commitErr != nil {
			return commitErr
		}
		if _, useErr := s.Host.Store().UseAuthorization(tx, auth.ID, hash, s.Host.Clock().NowISO()); useErr != nil {
			return useErr
		}
		if slotErr := s.Host.ReserveOutcomeAutonomySlotTx(tx, d, action); slotErr != nil {
			return slotErr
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
		_ = coord.Complete(prop.ID)
		return s.Host.ExecuteShadow(action, d, send)
	}

	result := sendTarget(s.Host.CallContext(""), tgt, action.Key, send, action.ReliedOn)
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
		_ = coord.Complete(prop.ID)
	}
	receipt := model.Receipt{
		ID:         ids.New("rcp"),
		ActionID:   action.ID,
		Outcome:    outcome,
		Proof:      proof,
		RecordedAt: s.Host.Clock().NowISO(),
	}
	if err := s.Host.Save("receipt", receipt.ID, receipt); err != nil {
		return s.recoverInterventionUnknown(action, "receipt save failed after dispatch: "+err.Error())
	}
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return s.recoverInterventionUnknown(action, "action save failed after dispatch: "+err.Error())
	}
	if outcomeAutonomyOn(d) && action.State == model.ActionConfirmed {
		if err := s.Host.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "execute", FindingID: action.FindingID, FindingType: action.FindingType, ActionID: action.ID,
			Detail: map[string]any{"target": action.Target, "pre_metric": action.PreMetric},
		}); err != nil {
			return receipt, err
		}
	}
	s.Host.Event("execute_intervention", map[string]any{
		"action_id":   action.ID,
		"finding_id":  action.FindingID,
		"proposal_id": prop.ID,
		"outcome":     outcome,
		"target":      action.Target,
	})
	if action.State == model.ActionConfirmed {
		_ = s.autoVerify(action)
	}
	return receipt, nil
}

// ReleaseInterventionProposal marks an action's committed coordinator proposal
// completed (used when an intervention is undone, settled as did_not_happen, or withdrawn).
func (s *Service) ReleaseInterventionProposal(actionID string, coord *Coordinator) error {
	if coord == nil {
		return nil
	}
	propRaw, err := s.Host.Store().Get("intervention_action_proposal", actionID)
	if err != nil || propRaw == nil {
		return err
	}
	prop, err := decode[InterventionProposal](propRaw)
	if err != nil {
		return err
	}
	return coord.Complete(prop.ID)
}

func (s *Service) releaseInterventionProposal(actionID string) error {
	return s.ReleaseInterventionProposal(actionID, &Coordinator{
		Store: s.Host.Store(),
		Clock: s.Host.Clock(),
	})
}

func (s *Service) recoverInterventionUnknown(action model.Action, reason string) (model.Receipt, error) {
	action.State = model.ActionUnknown
	receipt := model.Receipt{
		ID:         ids.New("rcp"),
		ActionID:   action.ID,
		Outcome:    model.ReceiptUnknown,
		Proof:      reason,
		RecordedAt: s.Host.Clock().NowISO(),
	}
	_ = s.Host.Save("action", action.ID, action)
	_ = s.Host.Save("receipt", receipt.ID, receipt)
	s.Host.Event("execute_intervention", map[string]any{
		"action_id":  action.ID,
		"finding_id": action.FindingID,
		"outcome":    model.ReceiptUnknown,
		"reason":     reason,
	})
	return receipt, fmt.Errorf("%s", reason)
}
