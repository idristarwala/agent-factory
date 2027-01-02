package decide

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

func (s *Service) Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error) {
	prop, err := s.Host.GetProposal(proposalID)
	if err != nil {
		return nil, err
	}
	c, err := s.Host.GetCase(prop.CaseID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return nil, err
	}
	if runtime, runErr := s.Host.RuntimeDomain(d); runErr == nil {
		d = runtime
	}
	cfg, err := s.Host.GetConfig(prop.ConfigurationID)
	if err != nil {
		return nil, err
	}
	names := cfg.Checks
	if len(names) == 0 {
		names = []string{"format", "allowed", "citations"}
	}
	if d.DecisionMemory.Enabled && !contains(names, "case_citations") {
		names = append(append([]string{}, names...), "case_citations")
	}
	var results []model.CheckResult
	retryReasons := []string{}
	retryLimit := 0
	blockFailed := false
	for _, name := range names {
		ran := true
		finding := model.CheckCouldNotTell
		detail := ""
		if skip[name] {
			ran = false
			detail = "check did not run"
		} else {
			finding, detail = s.runCheck(name, prop, d)
		}
		if !ran && finding == model.CheckPassed {
			finding = model.CheckCouldNotTell
		}
		res := model.CheckResult{ID: ids.New("chk"), ProposalID: prop.ID, CheckName: name, Finding: finding, Detail: detail, Ran: ran, CreatedAt: s.Host.Clock().NowISO()}
		if err := s.Host.Save("check", res.ID, res); err != nil {
			return nil, err
		}
		results = append(results, res)
		if finding == model.CheckFailed {
			if spec, ok := checks.Find(d.Checks, name); ok && spec.Action == checks.ActionRetry {
				retryReasons = append(retryReasons, detail)
				if spec.MaxRetries > retryLimit {
					retryLimit = spec.MaxRetries
				}
			} else {
				blockFailed = true
				obs.IncCheckBlock()
			}
		}
	}
	prop.CheckResults = results
	if err := s.Host.Save("proposal", prop.ID, prop); err != nil {
		return nil, err
	}
	failed, unknown := false, false
	for _, r := range results {
		if r.Finding == model.CheckFailed {
			failed = true
		}
		if r.Finding == model.CheckCouldNotTell {
			unknown = true
		}
	}
	if failed && !blockFailed && !unknown && len(retryReasons) > 0 {
		obs.IncCheckRetry()
		retried, retryResults, retryErr := s.retryAfterChecks(c, d, retryReasons, retryLimit)
		if retryErr != nil {
			return results, retryErr
		}
		if retried {
			return retryResults, nil
		}
	}
	if failed || unknown {
		if _, err := s.Host.SetCondition(c, model.CaseWaitingForPerson, first(strings.Join(retryReasons, "; "), "")); err != nil {
			return results, err
		}
	} else {
		route := s.routeReview(c, prop)
		if prop.HeldForPin || prop.ProposalSetID != "" {
			route = "person"
		}
		if c.Tainted && d.TaintPolicy.RequireApproval {
			route = "person"
		}
		if d.Arbiter.ColdVerifier && prop.ColdVerifierVerdict != "confirm" && prop.ColdVerifierVerdict != "correct" {
			route = "person"
		}
		route = s.applyPersonRequired(d, c, prop, route)
		c.ReviewRoute = route
		c = s.Host.PreserveSettledCase(c)
		if err := s.Host.SaveCase(c); err != nil {
			return results, err
		}
		if route == "standing" {
			if _, err := s.Host.SetCondition(c, model.CaseInProgress, ""); err != nil {
				return results, err
			}
		} else {
			reason := ""
			if prop.HeldForPin {
				reason = "a pinned human decision blocks this automated proposal"
			}
			if prop.ProposalSetID != "" {
				reason = first(reason, "this proposal belongs to a set and waits for an atomic set decision")
			}
			if _, err := s.Host.SetCondition(c, model.CaseWaitingForPerson, reason); err != nil {
				return results, err
			}
		}
	}
	s.Host.Event("check", map[string]any{"proposal_id": prop.ID, "results": results})
	return results, nil
}

func (s *Service) retryAfterChecks(c model.Case, d model.Domain, reasons []string, limit int) (bool, []model.CheckResult, error) {
	if limit <= 0 {
		limit = 1
	}
	if limit > checks.MaxRetries {
		limit = checks.MaxRetries
	}
	used := 0
	if c.Metadata != nil {
		used = int(asFloat(c.Metadata["check_retries"]))
	}
	if used >= limit || c.Attempts >= d.MaxAttempts {
		return false, nil, nil
	}
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	c.Metadata["check_retries"] = used + 1
	c.Metadata["check_retry_reasons"] = reasons
	c.ProposalID = ""
	c.Condition = model.CaseInProgress
	c.UpdatedAt = s.Host.Clock().NowISO()
	c = s.Host.PreserveSettledCase(c)
	if !c.Condition.Open() {
		return false, nil, nil
	}
	if err := s.Host.SaveCase(c); err != nil {
		return false, nil, err
	}
	s.Host.Event("check_retry", map[string]any{"case_id": c.ID, "reasons": reasons, "attempt": used + 1})
	if err := s.refreshSnapshotForRetry(c); err != nil {
		return false, nil, err
	}
	prop, err := s.Host.Propose(c.ID, "")
	if err != nil {
		return false, nil, err
	}
	results, err := s.Check(prop.ID, nil)
	return true, results, err
}

func (s *Service) runCheck(name string, prop model.Proposal, d model.Domain) (model.CheckFinding, string) {
	switch name {
	case "format":
		if prop.Complete && !prop.Truncated {
			if domainHasFields(d) && prop.AnswerKind != model.AnswerCannotAnswer && len(prop.Fields) == 0 {
				return model.CheckFailed, "structured fields missing"
			}
			return model.CheckPassed, "complete"
		}
		return model.CheckFailed, "incomplete"
	case "allowed":
		if prop.AnswerKind == model.AnswerCannotAnswer {
			return model.CheckPassed, "allowed"
		}
		if domainHasFields(d) {
			for _, spec := range d.AnswerFields {
				found := false
				for _, field := range prop.Fields {
					if field.Name != spec.Name {
						continue
					}
					found = true
					if err := validateFieldValue(spec, field.Value); err != nil {
						return model.CheckFailed, err.Error()
					}
				}
				if spec.Required && !found {
					return model.CheckFailed, "missing field " + spec.Name
				}
			}
			return model.CheckPassed, "allowed"
		}
		if contains(d.AllowedAnswers, fmt.Sprint(prop.Answer)) {
			return model.CheckPassed, "allowed"
		}
		return model.CheckFailed, "not allowed"
	case "citations":
		facts, _ := s.Host.SnapshotFacts(prop.SnapshotID)
		known := map[string]bool{}
		for _, fact := range facts {
			known[fact.ID] = true
		}
		cited := append([]string{}, prop.CitedEvidence...)
		for _, field := range prop.Fields {
			cited = append(cited, field.CitedEvidence...)
		}
		if len(s.Host.MissingCited(prop.CaseID, cited, known)) > 0 || contains(cited, "") {
			return model.CheckFailed, "citation missing"
		}
		return model.CheckPassed, "citations exist"
	case "case_citations":
		return s.Host.CheckCaseCitations(prop, d)
	}
	if spec, ok := checks.Find(d.Checks, name); ok {
		c, _ := s.Host.GetCase(prop.CaseID)
		facts, _ := s.Host.SnapshotFacts(prop.SnapshotID)
		result := checks.Evaluate(spec, checkContext(prop, c, facts))
		switch result.Finding {
		case "passed":
			return model.CheckPassed, result.Detail
		case "could_not_tell":
			return model.CheckCouldNotTell, result.Detail
		default:
			return model.CheckFailed, result.Detail
		}
	}
	if loaded := s.Host.LoadedDomain(d.ID); loaded.ID != "" || len(loaded.Hooks) > 0 {
		for _, hook := range loaded.Hooks {
			out, err := hook(map[string]any{"name": name, "proposal_id": prop.ID})
			if err != nil {
				return model.CheckCouldNotTell, err.Error()
			}
			if finding, ok := out["finding"].(string); ok {
				return model.CheckFinding(finding), fmt.Sprint(out["detail"])
			}
		}
	}
	return model.CheckCouldNotTell, "unknown check"
}

func (s *Service) MeasureChecker(name string, knownWrong []model.Proposal) map[string]any {
	slipped := 0
	for _, prop := range knownWrong {
		c, _ := s.Host.GetCase(prop.CaseID)
		d, _ := s.Host.GetDomain(c.DomainID)
		finding, _ := s.runCheck(name, prop, d)
		if finding == model.CheckPassed {
			slipped++
		}
	}
	rate := 0.0
	if len(knownWrong) > 0 {
		rate = float64(slipped) / float64(len(knownWrong))
	}
	s.Host.Mu().Lock()
	s.Host.Checker()[name] = map[string]int{"known_wrong": len(knownWrong), "passed_wrong": slipped}
	s.Host.Mu().Unlock()
	return map[string]any{"error_rate": rate, "known_wrong": len(knownWrong), "passed_wrong": slipped}
}

func (s *Service) applyPersonRequired(d model.Domain, c model.Case, prop model.Proposal, route string) string {
	if d.PersonRequired == nil || len(d.PersonRequired.When) == 0 {
		return route
	}
	if personRequiredMatches(d, c, prop, s) {
		return "person"
	}
	return route
}

func personRequiredMatches(d model.Domain, c model.Case, prop model.Proposal, s *Service) bool {
	mode := governanceMode(d)
	modes := d.PersonRequired.Modes
	if len(modes) == 0 {
		modes = []string{model.GovernanceHybrid, model.GovernanceHumanGoverned}
	}
	allowed := false
	for _, item := range modes {
		if strings.TrimSpace(item) == mode {
			allowed = true
			break
		}
	}
	if !allowed {
		return false
	}
	facts, _ := s.Host.SnapshotFacts(prop.SnapshotID)
	if whenNeedsPerson(d.PersonRequired.When, checkContext(prop, c, facts)) {
		return true
	}
	if prop.AnswerBeforeLessons == nil && len(prop.FieldsBeforeLessons) == 0 {
		return false
	}
	before := prop
	before.Answer = prop.AnswerBeforeLessons
	before.Fields = prop.FieldsBeforeLessons
	return whenNeedsPerson(d.PersonRequired.When, checkContext(before, c, facts))
}

func whenNeedsPerson(when map[string]any, ctx checks.Context) bool {
	for _, name := range whenFields(when) {
		name = strings.TrimPrefix(name, "proposal.")
		if _, ok := ctx.Fields[name]; !ok {
			return true
		}
	}
	ok, unknown := checks.WhenResult(when, ctx)
	return unknown || ok
}

func whenFields(raw map[string]any) []string {
	if raw == nil {
		return nil
	}
	var out []string
	for _, key := range []string{"field", "left", "right"} {
		if name, ok := raw[key].(string); ok && strings.TrimSpace(name) != "" {
			out = append(out, strings.TrimSpace(name))
		}
	}
	for _, key := range []string{"all", "any"} {
		switch items := raw[key].(type) {
		case []any:
			for _, item := range items {
				if child, ok := item.(map[string]any); ok {
					out = append(out, whenFields(child)...)
				}
			}
		case []map[string]any:
			for _, child := range items {
				out = append(out, whenFields(child)...)
			}
		}
	}
	if child, ok := raw["not"].(map[string]any); ok {
		out = append(out, whenFields(child)...)
	}
	return out
}

func governanceMode(d model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(d.Memory.GovernanceMode); mode != "" {
		return mode
	}
	return model.GovernanceHybrid
}

func (s *Service) routeReview(c model.Case, prop model.Proposal) string {
	d, _ := s.Host.GetDomain(c.DomainID)
	s.Host.Mu().Lock()
	sample := s.Host.RNG().Float64()
	s.Host.Mu().Unlock()
	if sample < d.RandomReviewRate {
		return "random"
	}
	if prop.Doubt >= 0.5 || prop.AnswerKind == model.AnswerCannotAnswer {
		return "uncertain"
	}
	if d.Risk == "high" || d.Risk == "critical" {
		return "consequential"
	}
	if s.Host.MatchingPermission(d, c, "decide") != nil {
		return "standing"
	}
	return "person"
}

func validDecisionVerdict(verdict string) bool {
	switch verdict {
	case "accept", "reject":
		return true
	default:
		return false
	}
}

func requiredCheckNames(d model.Domain, cfg model.Configuration) []string {
	names := cfg.Checks
	if len(names) == 0 {
		names = []string{"format", "allowed", "citations"}
	}
	if d.DecisionMemory.Enabled && !contains(names, "case_citations") {
		names = append(append([]string{}, names...), "case_citations")
	}
	return names
}

func latestCheckResults(prop model.Proposal, stored []map[string]any) ([]model.CheckResult, error) {
	if len(prop.CheckResults) > 0 {
		return append([]model.CheckResult{}, prop.CheckResults...), nil
	}
	latest := map[string]model.CheckResult{}
	order := []string{}
	for _, raw := range stored {
		check, err := decode[model.CheckResult](raw)
		if err != nil {
			return nil, err
		}
		prev, seen := latest[check.CheckName]
		if !seen {
			order = append(order, check.CheckName)
			latest[check.CheckName] = check
			continue
		}
		if check.CreatedAt > prev.CreatedAt || (check.CreatedAt == prev.CreatedAt && check.ID > prev.ID) {
			latest[check.CheckName] = check
		}
	}
	out := make([]model.CheckResult, 0, len(order))
	for _, name := range order {
		out = append(out, latest[name])
	}
	return out, nil
}

func (s *Service) refuseStandingUnlessChecksPassed(prop model.Proposal, d model.Domain, stored []map[string]any) error {
	passed, err := s.checksPassed(prop, d, stored)
	if err != nil {
		return err
	}
	if !passed {
		return s.Host.Refuse("Decide", "standing permission cannot decide until every check has passed")
	}
	return nil
}

// checksPassed says whether every required check passed on its latest result.
func (s *Service) checksPassed(prop model.Proposal, d model.Domain, stored []map[string]any) (bool, error) {
	cfg, err := s.Host.GetConfig(prop.ConfigurationID)
	if err != nil {
		return false, err
	}
	latest, err := latestCheckResults(prop, stored)
	if err != nil {
		return false, nil
	}
	byName := map[string]model.CheckResult{}
	for _, check := range latest {
		byName[check.CheckName] = check
		if check.Finding != model.CheckPassed {
			return false, nil
		}
	}
	for _, name := range requiredCheckNames(d, cfg) {
		check, ok := byName[name]
		if !ok || check.Finding != model.CheckPassed {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) Decide(proposalID, actorID, verdict, comment, standingID string) (model.Decision, error) {
	return s.DecideFields(proposalID, actorID, verdict, comment, standingID, nil)
}

func (s *Service) DecideFields(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision) (model.Decision, error) {
	return s.DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, false, "")
}

func (s *Service) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	if vote, handled, voteErr := s.maybeCalibrationVote(proposalID, actorID, verdict, comment, standingID, fieldDecisions); handled {
		return vote, voteErr
	}
	prepared, err := s.prepareDecision(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason, false)
	if err != nil {
		return model.Decision{}, err
	}
	return s.commitDecision(prepared)
}

// commitDecision records a prepared decision and acts on it.
func (s *Service) commitDecision(prepared preparedDecision) (model.Decision, error) {
	err := s.Host.Store().Tx(func(tx *sql.Tx) error {
		if prepared.dec.ByAgent() {
			// The arbiter takes a while. A person may have acted since.
			fresh, err := s.Host.GetCaseTx(tx, prepared.c.ID)
			if err != nil {
				return err
			}
			if !fresh.Condition.Open() || fresh.ProposalID != prepared.prop.ID {
				return errCaseMoved
			}
			prepared.c = fresh
		}
		return s.decidePreparedTx(tx, prepared)
	})
	if err != nil {
		if strings.Contains(err.Error(), "already decided") {
			s.Host.Event("decide_conflict", map[string]any{"proposal_id": prepared.prop.ID, "reason": err.Error()})
			return model.Decision{}, errs.NewConflict(err.Error())
		}
		return model.Decision{}, err
	}
	raw, err := s.Host.Store().Get("decision", prepared.dec.ID)
	if err != nil {
		return prepared.dec, err
	}
	if raw != nil {
		if stored, decodeErr := decode[model.Decision](raw); decodeErr == nil {
			prepared.dec = stored
		}
	}
	s.Host.Event("decide", map[string]any{"decision_id": prepared.dec.ID, "proposal_id": prepared.prop.ID, "field_decisions": prepared.dec.FieldDecisions, "confirmed_answer": prepared.dec.ConfirmedAnswer, "pinned": prepared.dec.Pinned, "pin_ids": prepared.dec.PinIDs})
	if prepared.dec.Verdict == "reject" {
		s.Host.RecordAntiPrecedent(prepared.d, prepared.c, prepared.prop, prepared.dec.ActorID, prepared.dec.Comment, prepared.prop.Answer)
	}
	for _, field := range prepared.dec.FieldDecisions {
		if field.Verdict == "corrected" || field.Verdict == "rejected" {
			rejected := field.ProposedValue
			if rejected == nil {
				rejected = prepared.prop.Answer
			}
			s.Host.RecordAntiPrecedent(prepared.d, prepared.c, prepared.prop, prepared.dec.ActorID, first(field.Rationale, prepared.dec.Comment), rejected)
		}
	}
	if !prepared.dec.ByAgent() {
		s.Host.AttributeMemoryOutcomes(prepared.c, prepared.d, prepared.dec, prepared.prop)
		_ = s.Host.SyncSettledMemory(prepared.d)
		s.Host.AttributeDecisionDrift(prepared.prop, prepared.dec)
	}
	if prepared.dec.Verdict == "accept" {
		s.applyDoneGateAfterDecision(prepared.c.ID)
		if gated, err := s.Host.GetCase(prepared.c.ID); err == nil && gated.Condition == model.CaseCompleted {
			_ = s.Host.SpawnDownstream(gated, prepared.d, prepared.prop, prepared.dec, "approved")
		}
	}
	return prepared.dec, nil
}

type preparedDecision struct {
	prop       model.Proposal
	c          model.Case
	d          model.Domain
	dec        model.Decision
	standingID string
	pin        bool
	pinReason  string
}

func (s *Service) prepareDecision(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string, allowSetMember bool) (preparedDecision, error) {
	if verdict == "" && len(fieldDecisions) > 0 {
		verdict = "accept"
	}
	if !validDecisionVerdict(verdict) {
		return preparedDecision{}, s.Host.Refuse("Decide", "verdict must be accept or reject")
	}
	prop, err := s.Host.GetProposal(proposalID)
	if err != nil {
		return preparedDecision{}, err
	}
	if !allowSetMember {
		setID, err := s.Host.Store().SetIDForProposal(prop.ID)
		if err != nil {
			return preparedDecision{}, err
		}
		if setID != "" {
			return preparedDecision{}, s.Host.Refuse("Decide", "this proposal belongs to a set; decide the set atomically")
		}
	}
	c, err := s.Host.GetCase(prop.CaseID)
	if err != nil {
		return preparedDecision{}, err
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return preparedDecision{}, err
	}
	checks, _ := s.Host.Store().Find("check", "proposal_id", prop.ID)
	hasCheck := len(checks) > 0
	if !hasCheck {
		return preparedDecision{}, s.Host.Refuse("Decide", "checks must run before a decision")
	}
	if prop.Flagged {
		return preparedDecision{}, s.Host.Refuse("Decide", first(prop.FlagReason, "proposal is flagged"))
	}
	if c.SnapshotID != prop.SnapshotID {
		return preparedDecision{}, s.Host.Refuse("Decide", "the snapshot is out of date")
	}
	actorKind := "person"
	if standingID != "" {
		perm, err := s.Host.GetPermission(standingID)
		if err != nil {
			return preparedDecision{}, err
		}
		if err := s.Host.AssertPermission(perm, d, c, "decide", 0); err != nil {
			return preparedDecision{}, s.Host.Refuse("Decide", err.Error())
		}
		actorKind = "standing_permission"
		actorID = standingID
		if err := s.Host.ColdVerifierBlocksAction(d, prop, true); err != nil {
			return preparedDecision{}, err
		}
		if d.PersonRequired != nil && personRequiredMatches(d, c, prop, s) {
			return preparedDecision{}, s.Host.Refuse("Decide", "person_required needs a person; a standing permission is not enough")
		}
		if c.Tainted && d.TaintPolicy.RequireApproval {
			return preparedDecision{}, s.Host.Refuse("Decide", "tainted run requires a recorded human approval")
		}
		if err := s.refuseStandingUnlessChecksPassed(prop, d, checks); err != nil {
			return preparedDecision{}, err
		}
	} else {
		person, err := s.Host.Person(actorID)
		if err != nil {
			return preparedDecision{}, err
		}
		if !hasAuthority(person, d, "decide") {
			return preparedDecision{}, s.Host.Refuse("Decide", "the person lacks authority")
		}
		if err := s.assertReviewAccess(c, d, actorID, standingID); err != nil {
			return preparedDecision{}, err
		}
	}
	dec := model.Decision{
		ID: ids.New("dec"), ProposalID: prop.ID, CaseID: c.ID, ActorID: actorID, ActorKind: actorKind,
		StandingPermissionID: standingID, Verdict: verdict, Comment: comment, DecidedAt: s.Host.Clock().NowISO(),
	}
	normalized, fieldErr := normalizeFieldDecisions(d, prop, actorID, s.Host.Clock().NowISO(), fieldDecisions)
	if fieldErr != nil {
		return preparedDecision{}, s.Host.Refuse("Decide", fieldErr.Error())
	}
	if len(normalized) > 0 {
		dec.FieldDecisions = normalized
		if anyFieldRejected(normalized, d) {
			verdict = "reject"
			dec.Verdict = "reject"
		} else {
			verdict = "accept"
			dec.Verdict = "accept"
			dec.ConfirmedAnswer = confirmedFieldMap(prop, normalized)
		}
	} else if verdict == "accept" {
		dec.ConfirmedAnswer = prop.Answer
		if domainHasFields(d) {
			dec.FieldDecisions = acceptAllFields(prop, actorID, s.Host.Clock().NowISO())
			dec.ConfirmedAnswer = fieldMapFromProposal(prop)
		}
	}
	if verdict == "accept" {
		automated := standingID != ""
		if automated || !pin {
			if err := s.refusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, automated); err != nil {
				return preparedDecision{}, err
			}
		}
	}
	if pin && standingID != "" {
		return preparedDecision{}, s.Host.Refuse("Decide", "only a person can pin a decision")
	}
	dec.Pinned = pin && verdict == "accept"
	return preparedDecision{prop: prop, c: c, d: d, dec: dec, standingID: standingID, pin: pin && verdict == "accept", pinReason: pinReason}, nil
}

func (s *Service) decidePreparedTx(tx *sql.Tx, prepared preparedDecision) error {
	prop, c, d, dec := prepared.prop, prepared.c, prepared.d, prepared.dec
	if prepared.standingID != "" {
		if _, err := s.Host.Store().ConsumeStanding(tx, prepared.standingID, 0, s.Host.Clock().NowISO()); err != nil {
			return err
		}
	}
	if err := s.Host.Store().RecordDecision(tx, prop.ID, dec.ID); err != nil {
		return err
	}
	if prepared.pin {
		pinIDs, err := s.pinDecisionTx(tx, d, c, dec, prepared.pinReason)
		if err != nil {
			return err
		}
		dec.PinIDs = pinIDs
		dec.Pinned = len(pinIDs) > 0
		prepared.dec = dec
	}
	if err := s.Host.Store().PutTx(tx, "decision", dec.ID, dec); err != nil {
		return err
	}
	if err := s.Host.Store().DeleteReviewClaimTx(tx, c.ID); err != nil {
		return err
	}
	c.ClaimedBy = ""
	c.ClaimedUntil = ""
	c.DecisionID = dec.ID
	c.UpdatedAt = s.Host.Clock().NowISO()
	if dec.Verdict == "accept" {
		c.Condition = model.CaseCompleted
		if err := s.Host.Store().CloseMembers(tx, c.ID); err != nil {
			return err
		}
	} else {
		c.Condition = model.CaseWaitingForPerson
	}
	if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
		return err
	}
	if dec.Verdict == "accept" && model.PracticeMode(d.ExecutionMode) {
		return s.Host.RecordShadowProposalTx(tx, d, c, prop, dec)
	}
	return nil
}
