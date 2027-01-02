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
}

// InterventionGate validates governance approval (autonomous arbiter, hybrid,
// or human_governed) immediately before executing a finding-driven action.
type InterventionGate func(d model.Domain, action model.Action, send map[string]any, hasHumanApproval bool) error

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

	var conflicts []ConflictFinding
	if req.Coordinator != nil && req.Proposal != nil {
		ok, found, evalErr := req.Coordinator.Evaluate(*req.Proposal)
		if evalErr != nil {
			return model.Action{}, model.Preview{}, evalErr
		}
		conflicts = found
		if !ok {
			return model.Action{}, model.Preview{}, s.Host.Refuse("Preview", fmt.Sprintf("intervention conflict: %s (%s)", found[0].Kind, found[0].Reason))
		}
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
	if len(conflicts) > 0 {
		extra := fmt.Sprintf("coordinator flagged %d non-blocking overlap(s)", len(conflicts))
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
		FindingType:   req.FindingType,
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
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	if err := s.Host.Save("preview", preview.ID, preview); err != nil {
		return model.Action{}, model.Preview{}, err
	}
	s.Host.Event("preview_intervention", map[string]any{
		"action_id":  action.ID,
		"preview_id": preview.ID,
		"finding_id": action.FindingID,
		"target":     action.Target,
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
	if needsSecond {
		auth.Status = "pending_second_approval"
		action.State = model.ActionPendingSecondApproval
	} else {
		action.State = model.ActionAuthorized
	}
	action.AuthorizationID = auth.ID
	if err := s.Host.Save("authorization", auth.ID, auth); err != nil {
		return model.Authorization{}, err
	}
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return model.Authorization{}, err
	}
	s.Host.Event("authorize_intervention", map[string]any{
		"authorization_id": auth.ID,
		"action_id":        action.ID,
		"finding_id":       action.FindingID,
		"actor_id":         actorID,
	})
	return auth, nil
}

// ExecuteIntervention runs a finding-driven action through the governance gate,
// atomic single-use authorization + durable send intention boundary, target
// dispatch, receipt persistence, and automatic readback verification without
// fabricating a CaseID or Decision.
func (s *Service) ExecuteIntervention(actionID string, content map[string]any, gate InterventionGate) (model.Receipt, error) {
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
	d, err := s.Host.GetDomain(action.DomainID)
	if err != nil {
		return model.Receipt{}, err
	}
	send := content
	if send == nil {
		send = action.Content
	}
	if action.AuthorizationID == "" || action.State == model.ActionPendingSecondApproval {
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

	hasHumanApproval := auth.ActorID != "" && auth.ActorID != "arbiter"
	if gate != nil {
		if err := gate(d, action, send, hasHumanApproval); err != nil {
			return model.Receipt{}, err
		}
	} else if !hasHumanApproval {
		return model.Receipt{}, s.Host.Refuse("Execute", "autonomous intervention requires a governance arbiter gate")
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
	for fact, expected := range action.ReliedOn {
		if fmt.Sprint(current[fact]) != fmt.Sprint(expected) {
			auth.Void = true
			auth.VoidReason = "relied-on facts changed"
			action.State = model.ActionVoid
			if err := s.Host.Save("authorization", auth.ID, auth); err != nil {
				return model.Receipt{}, err
			}
			if err := s.Host.Save("action", action.ID, action); err != nil {
				return model.Receipt{}, err
			}
			return model.Receipt{}, s.Host.Refuse("Execute", "relied-on facts differ from what was authorized")
		}
	}

	// Atomic strict boundary: consume single-use authorization and record durable send intention.
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		if _, err := s.Host.Store().UseAuthorization(tx, auth.ID, hash, s.Host.Clock().NowISO()); err != nil {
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
	s.Host.Event("execute_intervention", map[string]any{
		"action_id":  action.ID,
		"finding_id": action.FindingID,
		"outcome":    outcome,
		"target":     action.Target,
	})
	if action.State == model.ActionConfirmed {
		_ = s.autoVerify(action)
	}
	return receipt, nil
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
