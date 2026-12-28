package engine

import (
	"context"
	"fmt"
	"strings"

	"database/sql"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func (f *Factory) Propose(caseID, configurationID string) (model.Proposal, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Proposal{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Proposal{}, err
	}
	if c.SnapshotID == "" {
		return model.Proposal{}, f.refuse("Propose", "a snapshot is required")
	}
	pinned := configurationID
	if pinned == "" {
		pinned = d.CurrentConfigurationID
	}
	if pinned == "" {
		return model.Proposal{}, f.refuse("Propose", "the domain has no configuration")
	}
	cfg, err := f.getConfig(pinned)
	if err != nil {
		return model.Proposal{}, err
	}
	if cfg.DomainID != d.ID {
		return model.Proposal{}, f.refuse("Propose", "configuration does not belong to this domain")
	}
	cost := d.UnitCosts["propose"]
	if cost == 0 {
		cost = 1
	}
	reservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return model.Proposal{}, err
	}
	facts, err := f.SnapshotFacts(c.SnapshotID)
	if err != nil {
		_ = f.Store.ReleaseBudget(reservation)
		return model.Proposal{}, err
	}
	snapshotDoc := map[string]any{"facts": factDocs(facts)}
	applicable := f.applicableLessons(cfg, c.ID, facts)
	lessons := f.activeLessonStatements(cfg, c.ID, facts)
	req := providers.Request{
		Instructions: redact.Text(cfg.Instructions), Snapshot: asMap(redact.Value(snapshotDoc)),
		Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
	}
	if redact.ContainsSecret(req.Snapshot, "") || redact.ContainsSecret(req.Instructions, "") {
		_ = f.Store.ReleaseBudget(reservation)
		return model.Proposal{}, f.refuse("Propose", "credentials must never enter model input")
	}
	resp, err := f.proposeWithTools(c, d, req, facts, lessons)
	if err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, true)
		return model.Proposal{}, f.failModelCall(c, d, first(err.Error(), "model service failed"))
	}
	if updated, reloadErr := f.getCase(caseID); reloadErr == nil {
		c = updated
	}
	if resp.Failed {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, true)
		return model.Proposal{}, f.failModelCall(c, d, first(resp.FailureReason, "model service failed"))
	}
	if resp.Truncated {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	parsed := resp.Parsed
	if parsed == nil || parsed["answer"] == nil || parsed["reasons"] == nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "the answer is incomplete")
	}
	answer := parsed["answer"]
	cited := stringSlice(parsed["cited_evidence"])
	known := map[string]bool{}
	for _, fact := range facts {
		known[fact.ID] = true
	}
	for _, id := range cited {
		if !known[id] {
			_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
			return model.Proposal{}, f.refuse("Propose", "the answer cites evidence that does not exist")
		}
	}
	answer, _ = f.applyLessons(c.ID, cfg, facts, answer)
	applied := lessonIDs(applicable)
	kind := model.AnswerGiven
	reason := ""
	if fmt.Sprint(answer) == "cannot_answer" || parsed["cannot_answer"] == true {
		kind = model.AnswerCannotAnswer
		reason = first(fmt.Sprint(parsed["reason"]), "cannot answer")
	} else if !contains(d.AllowedAnswers, fmt.Sprint(answer)) {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "the answer is not allowed")
	}
	rawSnap, err := f.Store.Get("snapshot", c.SnapshotID)
	if err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if rawSnap == nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "a snapshot is required")
	}
	snap, err := decode[model.Snapshot](rawSnap)
	if err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	snap.Frozen = true
	prop := model.Proposal{
		ID: ids.New("prop"), CaseID: c.ID, SnapshotID: snap.ID, ConfigurationID: cfg.ID,
		AnswerKind: kind, Answer: answer, Reasons: stringSlice(parsed["reasons"]),
		Doubt: asFloat(parsed["doubt"]), LessonIDs: applied, CitedEvidence: cited,
		Complete: true, CreatedAt: f.Clock.NowISO(), CannotAnswerReason: reason,
	}
	if prop.LessonIDs == nil {
		prop.LessonIDs = []string{}
	}
	snap.UsedByProposalID = prop.ID
	if err := f.save("snapshot", snap.ID, snap); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if err := f.save("proposal", prop.ID, prop); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	c.ProposalID = prop.ID
	c.ConfigurationID = cfg.ID
	c.Attempts++
	c.UpdatedAt = f.Clock.NowISO()
	if err := f.save("case", c.ID, c); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if err := f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return model.Proposal{}, err
	}
	f.event("propose", map[string]any{"proposal_id": prop.ID, "configuration_id": cfg.ID, "case_id": c.ID})
	return prop, nil
}

func (f *Factory) recordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	body := map[string]any{"role": role, "provider": provider.Name(), "model": providers.ModelOf(provider)}
	if usage := usageFields(resp.Usage); usage != nil {
		for k, v := range usage {
			body[k] = v
		}
	}
	f.event("model_call", body)
	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	cost := 0.0
	if domainID != "" {
		if d, err := f.getDomain(domainID); err == nil {
			cost = usageCost(d, resp.Usage, 0)
		}
	}
	_ = f.Store.RecordUsage(ids.New("use"), domainID, role, resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, cost, f.Clock.NowISO())
}

func (f *Factory) settleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	cost := usageCost(d, usage, fallback)
	if failed && usage.TotalTokens == 0 && usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
		cost = 0
	}
	if reservation == "" {
		if cost == 0 {
			return nil
		}
		id, err := f.ReserveBudget(d.ID, cost)
		if err != nil {
			return err
		}
		return f.Store.SettleBudget(id, &cost)
	}
	if failed && cost == 0 {
		return f.Store.ReleaseBudget(reservation)
	}
	return f.Store.SettleBudget(reservation, &cost)
}

func (f *Factory) failModelCall(c model.Case, d model.Domain, reason string) error {
	c.Attempts++
	c.UpdatedAt = f.Clock.NowISO()
	if err := f.save("case", c.ID, c); err != nil {
		return err
	}
	if c.Attempts >= d.MaxAttempts {
		if _, err := f.setCondition(c, model.CaseWaitingForPerson, reason); err != nil {
			return err
		}
		return f.refuse("Propose", reason)
	}
	if _, err := f.setCondition(c, model.CaseWaitingForOutside, reason); err != nil {
		return err
	}
	return f.refuse("Propose", reason)
}

func lessonIDs(lessons []model.Lesson) []string {
	out := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		out = append(out, lesson.ID)
	}
	return out
}

func (f *Factory) complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	worker := f.ProviderFor("worker")
	if len(d.OfflineRules) > 0 && worker.Name() == "offline" {
		answer, reasons := applyOfflineRules(d.OfflineRules, facts, lessons, d.AllowedAnswers)
		cited := []any{}
		for _, fact := range facts {
			if fact.Sensitivity != model.SensitivitySecret {
				cited = append(cited, fact.ID)
			}
		}
		parsed := map[string]any{"answer": answer, "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	resp, err := worker.Complete(context.Background(), req)
	f.recordModelCall(d.ID, "worker", worker, resp)
	return resp, err
}

func applyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	byName := map[string]model.Evidence{}
	for _, fact := range facts {
		byName[fact.Name] = fact
	}
	lessonText := strings.ToLower(strings.Join(lessons, " "))
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		field, _ := rule["field"].(string)
		fact := byName[field]
		switch when {
		case "missing":
			if fact.Status != model.EvidencePresent {
				return answer, []any{"offline rule: missing " + field}
			}
		case "empty":
			if fact.Status != model.EvidencePresent || isEmpty(fact.Value) {
				return answer, []any{"offline rule: empty " + field}
			}
		}
	}
	if inferred, ok := learning.InferredAnswer(lessonText); ok && contains(allowed, inferred) {
		if inferred == "grouped" || strings.Contains(lessonText, "never split") || strings.Contains(lessonText, "same group") || strings.Contains(lessonText, "one group") {
			return inferred, []any{"offline rule: lesson statement"}
		}
	}
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		field, _ := rule["field"].(string)
		fact := byName[field]
		switch when {
		case "missing", "empty":
			continue
		case "contains":
			needle, _ := rule["value"].(string)
			if fact.Status == model.EvidencePresent && strings.Contains(strings.ToLower(fmt.Sprint(fact.Value)), strings.ToLower(needle)) {
				return answer, []any{"offline rule: contains"}
			}
		case "contains_any":
			text := strings.ToLower(fmt.Sprint(fact.Value))
			for _, v := range stringSlice(rule["values"]) {
				if strings.Contains(text, strings.ToLower(v)) {
					return answer, []any{"offline rule: contains_any"}
				}
			}
		case "truthy":
			if fact.Status == model.EvidencePresent && truthy(fact.Value) {
				return answer, []any{"offline rule: truthy"}
			}
		case "truthy_and_lesson":
			needle, _ := rule["lesson"].(string)
			if fact.Status == model.EvidencePresent && truthy(fact.Value) && strings.Contains(lessonText, strings.ToLower(needle)) {
				return answer, []any{"offline rule: truthy and lesson"}
			}
		case "distinct_gt":
			key, _ := rule["key"].(string)
			n := int(asFloat(rule["n"]))
			if fact.Status == model.EvidencePresent && distinctCount(fact.Value, key) > n {
				return answer, []any{"offline rule: distinct"}
			}
		case "lesson_and_distinct":
			needle, _ := rule["lesson"].(string)
			key, _ := rule["key"].(string)
			if strings.Contains(lessonText, strings.ToLower(needle)) && distinctCount(fact.Value, key) > 1 {
				return answer, []any{"offline rule: lesson and distinct"}
			}
		case "default":
			return answer, []any{"offline rule: default"}
		}
	}
	if len(allowed) > 0 {
		return allowed[0], []any{"offline default"}
	}
	return "cannot_answer", []any{"no rule matched"}
}

func (f *Factory) Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error) {
	prop, err := f.getProposal(proposalID)
	if err != nil {
		return nil, err
	}
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return nil, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return nil, err
	}
	cfg, err := f.getConfig(prop.ConfigurationID)
	if err != nil {
		return nil, err
	}
	names := cfg.Checks
	if len(names) == 0 {
		names = []string{"format", "allowed", "citations"}
	}
	var results []model.CheckResult
	for _, name := range names {
		ran := true
		finding := model.CheckCouldNotTell
		detail := ""
		if skip[name] {
			ran = false
			detail = "check did not run"
		} else {
			finding, detail = f.runCheck(name, prop, d)
		}
		if !ran && finding == model.CheckPassed {
			finding = model.CheckCouldNotTell
		}
		res := model.CheckResult{ID: ids.New("chk"), ProposalID: prop.ID, CheckName: name, Finding: finding, Detail: detail, Ran: ran, CreatedAt: f.Clock.NowISO()}
		if err := f.save("check", res.ID, res); err != nil {
			return nil, err
		}
		results = append(results, res)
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
	if failed || unknown {
		if _, err := f.setCondition(c, model.CaseWaitingForPerson, ""); err != nil {
			return results, err
		}
	} else {
		route := f.routeReview(c, prop)
		c.ReviewRoute = route
		if err := f.save("case", c.ID, c); err != nil {
			return results, err
		}
		if route == "standing" {
			if _, err := f.setCondition(c, model.CaseInProgress, ""); err != nil {
				return results, err
			}
		} else {
			if _, err := f.setCondition(c, model.CaseWaitingForPerson, ""); err != nil {
				return results, err
			}
		}
	}
	f.event("check", map[string]any{"proposal_id": prop.ID})
	return results, nil
}

func (f *Factory) runCheck(name string, prop model.Proposal, d model.Domain) (model.CheckFinding, string) {
	switch name {
	case "format":
		if prop.Complete && !prop.Truncated {
			return model.CheckPassed, "complete"
		}
		return model.CheckFailed, "incomplete"
	case "allowed":
		if prop.AnswerKind == model.AnswerCannotAnswer || contains(d.AllowedAnswers, fmt.Sprint(prop.Answer)) {
			return model.CheckPassed, "allowed"
		}
		return model.CheckFailed, "not allowed"
	case "citations":
		facts, _ := f.SnapshotFacts(prop.SnapshotID)
		known := map[string]bool{}
		for _, fact := range facts {
			known[fact.ID] = true
		}
		for _, id := range prop.CitedEvidence {
			if !known[id] {
				return model.CheckFailed, "citation missing"
			}
		}
		return model.CheckPassed, "citations exist"
	}
	if loaded := f.loadedDomain(d.ID); loaded.ID != "" || len(loaded.Hooks) > 0 {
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

func (f *Factory) MeasureChecker(name string, knownWrong []model.Proposal) map[string]any {
	slipped := 0
	for _, prop := range knownWrong {
		c, _ := f.getCase(prop.CaseID)
		d, _ := f.getDomain(c.DomainID)
		finding, _ := f.runCheck(name, prop, d)
		if finding == model.CheckPassed {
			slipped++
		}
	}
	rate := 0.0
	if len(knownWrong) > 0 {
		rate = float64(slipped) / float64(len(knownWrong))
	}
	f.mu.Lock()
	f.Checker[name] = map[string]int{"known_wrong": len(knownWrong), "passed_wrong": slipped}
	f.mu.Unlock()
	return map[string]any{"error_rate": rate, "known_wrong": len(knownWrong), "passed_wrong": slipped}
}

func (f *Factory) routeReview(c model.Case, prop model.Proposal) string {
	d, _ := f.getDomain(c.DomainID)
	f.mu.Lock()
	sample := f.RNG.Float64()
	f.mu.Unlock()
	if sample < d.RandomReviewRate {
		return "random"
	}
	if prop.Doubt >= 0.5 || prop.AnswerKind == model.AnswerCannotAnswer {
		return "uncertain"
	}
	if d.Risk == "high" || d.Risk == "critical" {
		return "consequential"
	}
	if f.matchingPermission(d, c, "decide") != nil {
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

func (f *Factory) Decide(proposalID, actorID, verdict, comment, standingID string) (model.Decision, error) {
	if !validDecisionVerdict(verdict) {
		return model.Decision{}, f.refuse("Decide", "verdict must be accept or reject")
	}
	prop, err := f.getProposal(proposalID)
	if err != nil {
		return model.Decision{}, err
	}
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return model.Decision{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Decision{}, err
	}
	checks, _ := f.Store.Find("check", "proposal_id", prop.ID)
	hasCheck := len(checks) > 0
	if !hasCheck {
		return model.Decision{}, f.refuse("Decide", "checks must run before a decision")
	}
	if prop.Flagged {
		return model.Decision{}, f.refuse("Decide", first(prop.FlagReason, "proposal is flagged"))
	}
	if c.SnapshotID != prop.SnapshotID {
		return model.Decision{}, f.refuse("Decide", "the snapshot is out of date")
	}
	actorKind := "person"
	if standingID != "" {
		perm, err := f.getPermission(standingID)
		if err != nil {
			return model.Decision{}, err
		}
		if err := f.assertPermission(perm, d, c, "decide", 0); err != nil {
			return model.Decision{}, f.refuse("Decide", err.Error())
		}
		actorKind = "standing_permission"
		actorID = standingID
	} else {
		person, err := f.person(actorID)
		if err != nil {
			return model.Decision{}, err
		}
		if !hasAuthority(person, d, "decide") {
			return model.Decision{}, f.refuse("Decide", "the person lacks authority")
		}
	}
	dec := model.Decision{
		ID: ids.New("dec"), ProposalID: prop.ID, CaseID: c.ID, ActorID: actorID, ActorKind: actorKind,
		StandingPermissionID: standingID, Verdict: verdict, Comment: comment, DecidedAt: f.Clock.NowISO(),
	}
	if verdict == "accept" {
		dec.ConfirmedAnswer = prop.Answer
	}
	err = f.Store.Tx(func(tx *sql.Tx) error {
		if standingID != "" {
			if _, err := f.Store.ConsumeStanding(tx, standingID, 0, f.Clock.NowISO()); err != nil {
				return err
			}
		}
		if err := f.Store.RecordDecision(tx, prop.ID, dec.ID); err != nil {
			return err
		}
		if err := f.Store.PutTx(tx, "decision", dec.ID, dec); err != nil {
			return err
		}
		c.DecisionID = dec.ID
		c.UpdatedAt = f.Clock.NowISO()
		if verdict == "accept" {
			c.Condition = model.CaseCompleted
			if err := f.Store.CloseMembers(tx, c.ID); err != nil {
				return err
			}
		} else {
			c.Condition = model.CaseWaitingForPerson
		}
		return f.Store.PutTx(tx, "case", c.ID, c)
	})
	if err != nil {
		if strings.Contains(err.Error(), "already decided") {
			f.event("decide_conflict", map[string]any{"proposal_id": prop.ID, "reason": err.Error()})
			return model.Decision{}, errs.NewConflict(err.Error())
		}
		return model.Decision{}, err
	}
	f.event("decide", map[string]any{"decision_id": dec.ID, "proposal_id": prop.ID})
	return dec, nil
}
