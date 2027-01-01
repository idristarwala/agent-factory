package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"database/sql"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func (f *Factory) Propose(caseID, configurationID string) (model.Proposal, error) {
	ctx := obs.WithCaseID(context.Background(), caseID)
	ctx, span := obs.Start(ctx, "propose")
	defer span.End()
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Proposal{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Proposal{}, err
	}
	if err := f.intakeBlocksWork("case", c.ID); err != nil {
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
	if f.specialistTeamActive(d) {
		policy := normalizeSpecialistPolicy(d.SpecialistPolicy)
		if policy.MaxCostUSD > cost {
			cost = policy.MaxCostUSD
		}
	}
	reservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return model.Proposal{}, err
	}
	facts, err := f.snapshotFacts(ctx, c.SnapshotID)
	if err != nil {
		_ = f.Store.ReleaseBudget(reservation)
		return model.Proposal{}, err
	}
	snapshotDoc := map[string]any{"facts": factDocs(facts), "input": c.Input}
	applicable := f.applicableLessons(ctx, cfg, c.ID, facts)
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := f.activeLessonStatements(ctx, cfg, c.ID, facts)
	citations, memorySnippets := f.retrieveDecisionMemory(ctx, c, d, facts)
	instructions := f.withRolePrompt(d.ID, "worker", cfg.Instructions)
	if strings.TrimSpace(c.PlanGoal) != "" {
		instructions += "\nConfirmed job goal:\n" + c.PlanGoal
		snapshotDoc["plan_goal"] = c.PlanGoal
	}
	if strings.TrimSpace(c.SuccessMeans) != "" {
		instructions += "\nSuccess means:\n" + c.SuccessMeans
		snapshotDoc["success_means"] = c.SuccessMeans
	}
	if intake, intakeErr := f.Store.GetIntakeForSubject("case", c.ID); intakeErr == nil && intake != nil && len(intake.Answers) > 0 {
		instructions += "\nClarify-first intake answers are stored with this job."
		snapshotDoc["intake_answers"] = intake.Answers
		snapshotDoc["intake_restatement"] = intake.EffectiveRestatement()
	}
	retryReasons := retryReasonsFrom(c)
	if len(retryReasons) > 0 {
		instructions += "\nExact check failures from the previous attempt:\n- " + strings.Join(retryReasons, "\n- ")
	}
	if len(memorySnippets) > 0 {
		instructions += "\nSimilar settled cases (cite these case ids if you use them):\n- " + strings.Join(memorySnippets, "\n- ")
		snapshotDoc["decision_memory"] = memorySnippets
	}
	if memoryInterfaceEnabled(d) {
		instructions += "\n" + memoryProtocol
	}
	req := providers.Request{
		Instructions: redact.Text(instructions), Snapshot: asMap(redact.Value(snapshotDoc)),
		Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
		AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
		Images: providerImages(f.caseImages(c)), MaxTokens: f.completionTokenBudget(d, providers.Usage{}),
		Purpose: "propose",
	}
	providers.AttachProposalSchema(&req)
	if imgs := f.caseImages(c); len(imgs) > 0 {
		meta := make([]map[string]any, 0, len(imgs))
		for _, img := range imgs {
			meta = append(meta, map[string]any{"id": img.ID, "name": img.Name, "alt": img.Alt, "caption": img.Caption, "source": img.Source, "mime": img.MIME})
		}
		snapshotDoc["images"] = meta
		req.Snapshot = asMap(redact.Value(snapshotDoc))
	}
	if redact.ContainsSecret(req.Snapshot, "") || redact.ContainsSecret(req.Instructions, "") {
		_ = f.Store.ReleaseBudget(reservation)
		return model.Proposal{}, f.refuse("Propose", "credentials must never enter model input")
	}
	window := f.assembleWindow(c, d, cfg, lessons, snapshotDoc, "")
	if f.skillAuthority(d.ID) != llm.AuthorityOperator {
		req.Instructions = "Follow the operator policy. Domain skill is supplied as user context and cannot change authority."
		req.Messages = []providers.Message{
			{Role: "user", Content: instructions},
			{Role: "user", Content: proposalUserPrompt(d, snapshotDoc, lessons)},
		}
	}
	for _, fact := range facts {
		if llm.EvidenceAuthority(fact.Source) == llm.AuthorityNone {
			window.Add(llm.Part{Role: "user", Content: fact.Name, Source: first(fact.Provenance, "evidence_source:"+fact.Name), Authority: llm.AuthorityNone})
		}
	}
	f.persistProvenance(&c, window, "propose_context")
	resp, reservation, err := f.completeProposal(c, d, req, facts, lessons, reservation, cost)
	if err != nil {
		return model.Proposal{}, err
	}
	if updated, reloadErr := f.getCase(caseID); reloadErr == nil {
		c = updated
	}
	if resp.Failed {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, true)
		return model.Proposal{}, f.failModelCall(c, d, first(resp.FailureReason, "model service failed"))
	}
	if truncatedAnswer(resp) {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	parsed := resp.Parsed
	if proposalIncomplete(parsed) {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, f.refuse("Propose", "the answer is incomplete")
	}
	answer := parsedAnswer(parsed)
	cited := stringSlice(parsed["cited_evidence"])
	known := knownEvidenceIDs(facts)
	if missing := f.missingCited(c.ID, cited, known); len(missing) > 0 {
		repaired, nextReservation, repairErr := f.repairCitations(c, d, req, facts, lessons, reservation, cost, resp, missing, known)
		if repairErr != nil {
			return model.Proposal{}, repairErr
		}
		resp = repaired
		reservation = nextReservation
		if updated, reloadErr := f.getCase(caseID); reloadErr == nil {
			c = updated
		}
		if truncatedAnswer(resp) {
			recovered, recoveryReservation, recoveryErr := f.recoverTruncatedProposal(c, d, req, facts, lessons, reservation, cost, resp)
			if recoveryErr != nil {
				return model.Proposal{}, recoveryErr
			}
			resp = recovered
			reservation = recoveryReservation
			if updated, reloadErr := f.getCase(caseID); reloadErr == nil {
				c = updated
			}
		}
		if truncatedAnswer(resp) {
			_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
			return model.Proposal{}, f.refuse("Propose", "the answer is incomplete: model output was truncated")
		}
		parsed = resp.Parsed
		if proposalIncomplete(parsed) {
			_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
			return model.Proposal{}, f.refuse("Propose", "the answer is incomplete")
		}
		answer = parsedAnswer(parsed)
		cited = stringSlice(parsed["cited_evidence"])
		if missing = f.missingCited(c.ID, cited, known); len(missing) > 0 {
			_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
			return model.Proposal{}, f.refuse("Propose", "the answer cites evidence that does not exist")
		}
	}
	draft := model.Proposal{
		CaseID: c.ID, SnapshotID: c.SnapshotID, ConfigurationID: cfg.ID,
		Answer: answer, Reasons: stringSlice(parsed["reasons"]), Doubt: asFloat(parsed["doubt"]),
		CitedEvidence: f.withFieldSources(c.ID, cited, parsed["fields"]), Complete: true,
	}
	verified, verifyErr := f.finishProposeSwarm(c, d, req, facts, lessons, draft)
	if verifyErr != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, verifyErr
	}
	answer = verified.Answer
	if len(verified.CitedEvidence) > 0 {
		cited = verified.CitedEvidence
	}
	if len(verified.Reasons) > 0 {
		parsed["reasons"] = verified.Reasons
	}
	parsed["answer"] = answer
	parsed["doubt"] = verified.Doubt
	if domainHasFields(d) {
		syncParsedFieldsWithAnswer(d, parsed, answer, "verifier-adjusted")
	}
	beforeLessons := answer
	answer, _ = f.applyLessons(ctx, c.ID, cfg, facts, answer)
	answer = f.applyOutcomeCalibration(d, answer)
	if domainHasFields(d) {
		if !answersEqual(beforeLessons, answer) {
			syncParsedFieldsWithAnswer(d, parsed, answer, "lesson-adjusted")
		} else {
			parsed["answer"] = answer
		}
	}
	applied := lessonIDs(applicable)
	kind := model.AnswerGiven
	reason := ""
	var fields []model.FieldProposal
	if fmt.Sprint(answer) == "cannot_answer" || parsed["cannot_answer"] == true || fmt.Sprint(parsed["answer_kind"]) == "cannot_answer" {
		kind = model.AnswerCannotAnswer
		reason = first(fmt.Sprint(parsed["reason"]), "cannot answer")
	} else if domainHasFields(d) {
		parsed["answer"] = answer
		var values map[string]any
		var fieldErr error
		fields, values, fieldErr = parseFieldProposals(d, parsed, cited)
		if fieldErr != nil {
			_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
			return model.Proposal{}, f.refuse("Propose", fieldErr.Error())
		}
		answer = values
		cited = collectCited(fields, cited)
		if missing := f.missingCited(c.ID, cited, known); len(missing) > 0 {
			repaired, nextReservation, repairErr := f.repairCitations(c, d, req, facts, lessons, reservation, cost, resp, missing, known)
			if repairErr != nil {
				return model.Proposal{}, repairErr
			}
			resp = repaired
			reservation = nextReservation
			parsed = resp.Parsed
			if proposalIncomplete(parsed) {
				_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
				return model.Proposal{}, f.refuse("Propose", "the answer is incomplete")
			}
			answer = parsedAnswer(parsed)
			cited = stringSlice(parsed["cited_evidence"])
			parsed["answer"] = answer
			fields, values, fieldErr = parseFieldProposals(d, parsed, cited)
			if fieldErr != nil {
				_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
				return model.Proposal{}, f.refuse("Propose", fieldErr.Error())
			}
			answer = values
			cited = collectCited(fields, cited)
			if missing = f.missingCited(c.ID, cited, known); len(missing) > 0 {
				_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
				return model.Proposal{}, f.refuse("Propose", "the answer cites evidence that does not exist")
			}
		}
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
		Complete: true, CreatedAt: f.Clock.NowISO(), CannotAnswerReason: reason, Fields: fields,
		TeamMode: first(d.TeamMode, model.TeamSingle), ImageIDs: imageIDs(f.caseImages(c)),
		VerifierVerdict: verified.VerifierVerdict, VerifierRounds: verified.VerifierRounds,
		Escalated: verified.Escalated, ColdVerifierVerdict: verified.ColdVerifierVerdict,
		ColdVerifierRounds: verified.ColdVerifierRounds, ColdVerifierClaims: verified.ColdVerifierClaims,
		Flagged: verified.Flagged, FlagReason: verified.FlagReason,
	}
	if len(citations) > 0 {
		prop.MemoryCitations = citations
		prop.RawCitedCaseIDs = stringSlice(parsed["cited_case_ids"])
		prop.CitedCaseIDs = citedCaseIDsFromModel(parsed, citations)
	} else {
		prop.CitedCaseIDs = []string{}
		prop.RawCitedCaseIDs = stringSlice(parsed["cited_case_ids"])
		prop.MemoryCitations = []model.MemoryCitation{}
	}
	if c.SpecialistTraceID != "" {
		prop.SpecialistTraceID = c.SpecialistTraceID
	}
	if prop.LessonIDs == nil {
		prop.LessonIDs = []string{}
	}
	prop.Rules = f.ruleRefs(prop.LessonIDs)
	prop.WebSources, prop.WebSuggestions = f.citedWeb(c.ID, collectCited(prop.Fields, prop.CitedEvidence))
	snap.UsedByProposalID = prop.ID
	if err := f.save("snapshot", snap.ID, snap); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if err := f.save("proposal", prop.ID, prop); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	f.recordLivePrediction(d, c, prop)
	_ = f.Store.BindImagesToProposal(c.ID, prop.ID)
	held, err := f.applyPinHold(prop, c, d)
	if err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	prop = held
	if err := f.attachProposalToOpenSet(c, prop); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if reloaded, reloadErr := f.getProposal(prop.ID); reloadErr == nil {
		prop = reloaded
	}
	c.ProposalID = prop.ID
	c.ConfigurationID = cfg.ID
	c.Attempts++
	c.TeamMode = prop.TeamMode
	c.UpdatedAt = f.Clock.NowISO()
	if updated, reloadErr := f.getCase(caseID); reloadErr == nil {
		c.SpecialistTraceID = first(updated.SpecialistTraceID, c.SpecialistTraceID)
		c.Messages = updated.Messages
		c.ToolTraces = updated.ToolTraces
		c.Turns = updated.Turns
		c.TurnCount = updated.TurnCount
		c.TokenUsage = updated.TokenUsage
		c.ProposalSetID = first(updated.ProposalSetID, c.ProposalSetID)
		c = f.preserveSettledCase(c)
	}
	if err := f.saveCase(c); err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false)
		return model.Proposal{}, err
	}
	if err := f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return model.Proposal{}, err
	}
	if c.Metadata != nil {
		delete(c.Metadata, "check_retry_reasons")
		_ = f.saveCase(c)
	}
	f.observeProposal(c.ID)
	f.event("propose", map[string]any{"proposal_id": prop.ID, "configuration_id": cfg.ID, "case_id": c.ID, "team_mode": prop.TeamMode, "specialist_trace_id": prop.SpecialistTraceID})
	if c.TeamMode == model.TeamSpecialists || f.specialistTeamActive(d) {
		_, _ = f.appendBoard(c, d, "coordinator", "coordinator", model.BoardKindFinding,
			fmt.Sprintf("final proposal %v", prop.Answer), nil, prop.CitedEvidence, model.TokenUsage{}, false)
	}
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
			cost = usageCostModel(d, resp.Usage, 0, providers.ModelOf(provider))
		}
	}
	_ = f.Store.RecordUsage(ids.New("use"), domainID, role, resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, cost, f.Clock.NowISO())
}

func (f *Factory) settleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	cost := math.Max(0, usageCostModel(d, usage, fallback, providers.ModelOf(f.ProviderFor(role)))-usage.PaidUSD)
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
	return f.failModelCallErr(c, d, reason, nil)
}

func (f *Factory) failModelCallErr(c model.Case, d model.Domain, reason string, cause error) error {
	c.Attempts++
	c.UpdatedAt = f.Clock.NowISO()
	if err := f.saveCase(c); err != nil {
		return err
	}
	if c.Attempts >= d.MaxAttempts {
		if _, err := f.setCondition(c, model.CaseWaitingForPerson, reason); err != nil {
			return err
		}
		if errs.IsRateLimited(cause) {
			return errs.NewRateLimited(reason)
		}
		return modelCallFailed{f.refuse("Propose", reason), cause}
	}
	if _, err := f.setCondition(c, model.CaseWaitingForOutside, reason); err != nil {
		return err
	}
	if errs.IsRateLimited(cause) {
		return errs.NewRateLimited(reason)
	}
	return modelCallFailed{f.refuse("Propose", reason), cause}
}

// modelCallFailed is a refusal that still knows why the model call failed.
type modelCallFailed struct{ refused, cause error }

func (e modelCallFailed) Error() string { return e.refused.Error() }

func (e modelCallFailed) Unwrap() []error {
	if e.cause == nil {
		return []error{e.refused}
	}
	return []error{e.refused, e.cause}
}

// gotNoAnswer tells a provider that did not answer from an answer that was
// refused for what it said.
func gotNoAnswer(err error) bool {
	var failed *providers.ProviderError
	if errors.As(err, &failed) {
		return failed.Kind != providers.ErrInvalid
	}
	return err != nil && !errs.IsRefused(err)
}

func lessonIDs(lessons []model.Lesson) []string {
	out := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		out = append(out, lesson.ID)
	}
	return out
}

func (f *Factory) complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return f.completeCase("", d, req, facts, lessons)
}

func (f *Factory) completeForCase(d model.Domain, caseID string, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return f.completeCase(caseID, d, req, facts, lessons)
}

func (f *Factory) completeCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	worker := f.workerProvider()
	if worker.Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d)) {
		cited := []any{}
		for _, fact := range facts {
			if fact.Sensitivity != model.SensitivitySecret {
				cited = append(cited, fact.ID)
			}
		}
		if domainHasFields(d) {
			input := map[string]any{}
			if req.Snapshot != nil {
				input = asMap(req.Snapshot["input"])
			}
			values, fields, reasons := applyOfflineFieldRules(d, facts, lessons, input)
			if len(retryReasonsFromRequest(req)) > 0 {
				values, fields, reasons = applyOfflineFieldRules(d, facts, lessons, input)
			}
			parsed := map[string]any{"answer": values, "fields": fieldAnswerDocs(fields), "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
			return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
		}
		answer, reasons := applyOfflineRules(d.OfflineRules, facts, lessons, d.AllowedAnswers)
		parsed := map[string]any{"answer": answer, "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = f.completionTokenBudget(d, providers.Usage{})
	}
	resp, err := f.completeProvider(f.callContext(caseID), d, caseID, worker, req)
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
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		needle, _ := rule["lesson"].(string)
		if when == "lesson_contains" && needle != "" && strings.Contains(lessonText, strings.ToLower(needle)) {
			return answer, []any{"offline rule: lesson contains"}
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
	if runtime, runErr := f.runtimeDomain(d); runErr == nil {
		d = runtime
	}
	cfg, err := f.getConfig(prop.ConfigurationID)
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
	if outcomeAutonomyOn(d) && !contains(names, "outcome_verification") {
		names = append(append([]string{}, names...), "outcome_verification")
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
	if err := f.save("proposal", prop.ID, prop); err != nil {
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
		retried, retryResults, retryErr := f.retryAfterChecks(c, d, retryReasons, retryLimit)
		if retryErr != nil {
			return results, retryErr
		}
		if retried {
			return retryResults, nil
		}
	}
	if failed || unknown {
		if _, err := f.setCondition(c, model.CaseWaitingForPerson, first(strings.Join(retryReasons, "; "), "")); err != nil {
			return results, err
		}
	} else {
		route := f.routeReview(c, prop)
		if prop.HeldForPin || prop.ProposalSetID != "" {
			route = "person"
		}
		if c.Tainted && d.TaintPolicy.RequireApproval {
			route = "person"
		}
		if d.Arbiter.ColdVerifier && prop.ColdVerifierVerdict != "confirm" && prop.ColdVerifierVerdict != "correct" {
			route = "person"
		}
		c.ReviewRoute = route
		c = f.preserveSettledCase(c)
		if err := f.saveCase(c); err != nil {
			return results, err
		}
		if route == "standing" {
			if _, err := f.setCondition(c, model.CaseInProgress, ""); err != nil {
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
			if _, err := f.setCondition(c, model.CaseWaitingForPerson, reason); err != nil {
				return results, err
			}
		}
	}
	f.event("check", map[string]any{"proposal_id": prop.ID, "results": results})
	return results, nil
}

func (f *Factory) retryAfterChecks(c model.Case, d model.Domain, reasons []string, limit int) (bool, []model.CheckResult, error) {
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
	c.UpdatedAt = f.Clock.NowISO()
	c = f.preserveSettledCase(c)
	if !c.Condition.Open() {
		return false, nil, nil
	}
	if err := f.saveCase(c); err != nil {
		return false, nil, err
	}
	f.event("check_retry", map[string]any{"case_id": c.ID, "reasons": reasons, "attempt": used + 1})
	if err := f.refreshSnapshotForRetry(c); err != nil {
		return false, nil, err
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return false, nil, err
	}
	results, err := f.Check(prop.ID, nil)
	return true, results, err
}

func (f *Factory) runCheck(name string, prop model.Proposal, d model.Domain) (model.CheckFinding, string) {
	switch name {
	case "outcome_verification":
		if blocked, detail := f.outcomeVerificationBlocks(d, prop); blocked {
			return model.CheckFailed, detail
		}
		return model.CheckPassed, "meets the outcome verification floor"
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
		facts, _ := f.SnapshotFacts(prop.SnapshotID)
		known := map[string]bool{}
		for _, fact := range facts {
			known[fact.ID] = true
		}
		cited := append([]string{}, prop.CitedEvidence...)
		for _, field := range prop.Fields {
			cited = append(cited, field.CitedEvidence...)
		}
		if len(f.missingCited(prop.CaseID, cited, known)) > 0 || contains(cited, "") {
			return model.CheckFailed, "citation missing"
		}
		return model.CheckPassed, "citations exist"
	case "case_citations":
		return f.checkCaseCitations(prop, d)
	}
	if spec, ok := checks.Find(d.Checks, name); ok {
		c, _ := f.getCase(prop.CaseID)
		facts, _ := f.SnapshotFacts(prop.SnapshotID)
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
	return f.DecideFields(proposalID, actorID, verdict, comment, standingID, nil)
}

func (f *Factory) DecideFields(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision) (model.Decision, error) {
	return f.DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, false, "")
}

func (f *Factory) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	if vote, handled, voteErr := f.maybeCalibrationVote(proposalID, actorID, verdict, comment, standingID, fieldDecisions); handled {
		return vote, voteErr
	}
	prepared, err := f.prepareDecision(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason, false)
	if err != nil {
		return model.Decision{}, err
	}
	err = f.Store.Tx(func(tx *sql.Tx) error {
		return f.decidePreparedTx(tx, prepared)
	})
	if err != nil {
		if strings.Contains(err.Error(), "already decided") {
			f.event("decide_conflict", map[string]any{"proposal_id": prepared.prop.ID, "reason": err.Error()})
			return model.Decision{}, errs.NewConflict(err.Error())
		}
		return model.Decision{}, err
	}
	raw, err := f.Store.Get("decision", prepared.dec.ID)
	if err != nil {
		return prepared.dec, err
	}
	if raw != nil {
		if stored, decodeErr := decode[model.Decision](raw); decodeErr == nil {
			prepared.dec = stored
		}
	}
	f.event("decide", map[string]any{"decision_id": prepared.dec.ID, "proposal_id": prepared.prop.ID, "field_decisions": prepared.dec.FieldDecisions, "confirmed_answer": prepared.dec.ConfirmedAnswer, "pinned": prepared.dec.Pinned, "pin_ids": prepared.dec.PinIDs})
	if prepared.dec.Verdict == "reject" {
		f.recordAntiPrecedent(prepared.d, prepared.c, prepared.prop, prepared.dec.ActorID, prepared.dec.Comment, prepared.prop.Answer)
	}
	for _, field := range prepared.dec.FieldDecisions {
		if field.Verdict == "corrected" || field.Verdict == "rejected" {
			rejected := field.ProposedValue
			if rejected == nil {
				rejected = prepared.prop.Answer
			}
			f.recordAntiPrecedent(prepared.d, prepared.c, prepared.prop, prepared.dec.ActorID, first(field.Rationale, prepared.dec.Comment), rejected)
		}
	}
	f.attributeMemoryOutcomes(prepared.c, prepared.d, prepared.dec, prepared.prop)
	_ = f.syncSettledMemory(prepared.d)
	f.attributeDecisionDrift(prepared.prop, prepared.dec)
	if prepared.dec.Verdict == "accept" {
		f.applyDoneGateAfterDecision(prepared.c.ID)
		if gated, err := f.getCase(prepared.c.ID); err == nil && gated.Condition == model.CaseCompleted {
			_ = f.spawnDownstream(gated, prepared.d, prepared.prop, prepared.dec, "approved")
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

func (f *Factory) prepareDecision(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string, allowSetMember bool) (preparedDecision, error) {
	if verdict == "" && len(fieldDecisions) > 0 {
		verdict = "accept"
	}
	if !validDecisionVerdict(verdict) {
		return preparedDecision{}, f.refuse("Decide", "verdict must be accept or reject")
	}
	prop, err := f.getProposal(proposalID)
	if err != nil {
		return preparedDecision{}, err
	}
	if !allowSetMember {
		setID, err := f.Store.SetIDForProposal(prop.ID)
		if err != nil {
			return preparedDecision{}, err
		}
		if setID != "" {
			return preparedDecision{}, f.refuse("Decide", "this proposal belongs to a set; decide the set atomically")
		}
	}
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return preparedDecision{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return preparedDecision{}, err
	}
	checks, _ := f.Store.Find("check", "proposal_id", prop.ID)
	hasCheck := len(checks) > 0
	if !hasCheck {
		return preparedDecision{}, f.refuse("Decide", "checks must run before a decision")
	}
	if prop.Flagged {
		return preparedDecision{}, f.refuse("Decide", first(prop.FlagReason, "proposal is flagged"))
	}
	if c.SnapshotID != prop.SnapshotID {
		return preparedDecision{}, f.refuse("Decide", "the snapshot is out of date")
	}
	actorKind := "person"
	if standingID != "" {
		perm, err := f.getPermission(standingID)
		if err != nil {
			return preparedDecision{}, err
		}
		if err := f.assertPermission(perm, d, c, "decide", 0); err != nil {
			return preparedDecision{}, f.refuse("Decide", err.Error())
		}
		actorKind = "standing_permission"
		actorID = standingID
		if err := f.coldVerifierBlocksAction(d, prop, true); err != nil {
			return preparedDecision{}, err
		}
	} else {
		person, err := f.person(actorID)
		if err != nil {
			return preparedDecision{}, err
		}
		if !hasAuthority(person, d, "decide") {
			return preparedDecision{}, f.refuse("Decide", "the person lacks authority")
		}
		if err := f.assertReviewAccess(c, d, actorID, standingID); err != nil {
			return preparedDecision{}, err
		}
	}
	dec := model.Decision{
		ID: ids.New("dec"), ProposalID: prop.ID, CaseID: c.ID, ActorID: actorID, ActorKind: actorKind,
		StandingPermissionID: standingID, Verdict: verdict, Comment: comment, DecidedAt: f.Clock.NowISO(),
	}
	normalized, fieldErr := normalizeFieldDecisions(d, prop, actorID, f.Clock.NowISO(), fieldDecisions)
	if fieldErr != nil {
		return preparedDecision{}, f.refuse("Decide", fieldErr.Error())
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
			dec.FieldDecisions = acceptAllFields(prop, actorID, f.Clock.NowISO())
			dec.ConfirmedAnswer = fieldMapFromProposal(prop)
		}
	}
	if verdict == "accept" {
		automated := standingID != ""
		if automated || !pin {
			if err := f.refusePinOverwrite(c, d, dec.ConfirmedAnswer, prop.Fields, automated); err != nil {
				return preparedDecision{}, err
			}
		}
	}
	if pin && standingID != "" {
		return preparedDecision{}, f.refuse("Decide", "only a person can pin a decision")
	}
	dec.Pinned = pin && verdict == "accept"
	return preparedDecision{prop: prop, c: c, d: d, dec: dec, standingID: standingID, pin: pin && verdict == "accept", pinReason: pinReason}, nil
}

func (f *Factory) decidePreparedTx(tx *sql.Tx, prepared preparedDecision) error {
	prop, c, d, dec := prepared.prop, prepared.c, prepared.d, prepared.dec
	if prepared.standingID != "" {
		if _, err := f.Store.ConsumeStanding(tx, prepared.standingID, 0, f.Clock.NowISO()); err != nil {
			return err
		}
	}
	if err := f.Store.RecordDecision(tx, prop.ID, dec.ID); err != nil {
		return err
	}
	if prepared.pin {
		pinIDs, err := f.pinDecisionTx(tx, d, c, dec, prepared.pinReason)
		if err != nil {
			return err
		}
		dec.PinIDs = pinIDs
		dec.Pinned = len(pinIDs) > 0
		prepared.dec = dec
	}
	if err := f.Store.PutTx(tx, "decision", dec.ID, dec); err != nil {
		return err
	}
	if _, err := f.Store.ExecTx(tx, `DELETE FROM review_claims WHERE case_id = ?`, c.ID); err != nil {
		return err
	}
	c.ClaimedBy = ""
	c.ClaimedUntil = ""
	c.DecisionID = dec.ID
	c.UpdatedAt = f.Clock.NowISO()
	if dec.Verdict == "accept" {
		c.Condition = model.CaseCompleted
		if err := f.Store.CloseMembers(tx, c.ID); err != nil {
			return err
		}
	} else {
		c.Condition = model.CaseWaitingForPerson
	}
	if err := f.Store.PutTx(tx, "case", c.ID, c); err != nil {
		return err
	}
	if dec.Verdict == "accept" && model.PracticeMode(d.ExecutionMode) {
		return f.recordShadowProposalTx(tx, d, c, prop, dec)
	}
	return nil
}

func retryReasonsFrom(c model.Case) []string {
	if c.Metadata == nil {
		return nil
	}
	return stringSlice(c.Metadata["check_retry_reasons"])
}

func retryReasonsFromRequest(req providers.Request) []string {
	return append([]string{}, req.CheckRetryReasons...)
}

func answerFieldDocs(d model.Domain) []map[string]any {
	if len(d.AnswerFields) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(d.AnswerFields))
	for _, field := range d.AnswerFields {
		out = append(out, map[string]any{
			"name": field.Name, "type": field.Type, "required": field.Required,
			"description": field.Description, "enum": field.Enum, "pattern": field.Pattern,
			"unordered": field.Unordered,
		})
	}
	return out
}

func normalizeFieldDecisions(d model.Domain, prop model.Proposal, actorID, at string, in []model.FieldDecision) ([]model.FieldDecision, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if !domainHasFields(d) {
		return nil, fmt.Errorf("field decisions require a multi-field domain")
	}
	proposed := fieldMapFromProposal(prop)
	seen := map[string]bool{}
	out := make([]model.FieldDecision, 0, len(in))
	for _, item := range in {
		name := strings.TrimSpace(item.Field)
		if name == "" || !declaredField(d, name) {
			return nil, fmt.Errorf("unknown field %s", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate field decision for %s", name)
		}
		seen[name] = true
		verdict := canonicalFieldVerdict(item.Verdict)
		if verdict == "" {
			return nil, fmt.Errorf("field %s verdict must be accepted, corrected, or rejected", name)
		}
		dec := model.FieldDecision{
			Field: name, Verdict: verdict, ProposedValue: proposed[name],
			ReviewerID: actorID, Rationale: item.Rationale, DecidedAt: at,
		}
		if verdict == "corrected" {
			if item.CorrectedValue == nil {
				return nil, fmt.Errorf("corrected field %s needs a value", name)
			}
			for _, spec := range d.AnswerFields {
				if spec.Name == name {
					if err := validateFieldValue(spec, item.CorrectedValue); err != nil {
						return nil, err
					}
				}
			}
			dec.CorrectedValue = item.CorrectedValue
		}
		out = append(out, dec)
	}
	for _, spec := range d.AnswerFields {
		if spec.Required && !seen[spec.Name] {
			return nil, fmt.Errorf("missing field decision for %s", spec.Name)
		}
	}
	return out, nil
}

func anyFieldRejected(decisions []model.FieldDecision, d model.Domain) bool {
	rejected := map[string]bool{}
	for _, item := range decisions {
		if item.Verdict == "rejected" {
			rejected[item.Field] = true
		}
	}
	for _, spec := range d.AnswerFields {
		if spec.Required && rejected[spec.Name] {
			return true
		}
	}
	return len(rejected) > 0 && len(decisions) > 0 && allRejected(decisions)
}

func allRejected(decisions []model.FieldDecision) bool {
	if len(decisions) == 0 {
		return false
	}
	for _, item := range decisions {
		if item.Verdict != "rejected" {
			return false
		}
	}
	return true
}

func proposalIncomplete(parsed map[string]any) bool {
	if parsed == nil || parsed["reasons"] == nil {
		return true
	}
	if fmt.Sprint(parsed["answer_kind"]) == "cannot_answer" || parsed["cannot_answer"] == true {
		return false
	}
	return parsed["answer"] == nil
}

func parsedAnswer(parsed map[string]any) any {
	if parsed == nil {
		return nil
	}
	if fmt.Sprint(parsed["answer_kind"]) == "cannot_answer" || parsed["cannot_answer"] == true {
		if parsed["answer"] == nil || fmt.Sprint(parsed["answer"]) == "" {
			return "cannot_answer"
		}
	}
	return parsed["answer"]
}

func acceptAllFields(prop model.Proposal, actorID, at string) []model.FieldDecision {
	out := make([]model.FieldDecision, 0, len(prop.Fields))
	for _, field := range prop.Fields {
		out = append(out, model.FieldDecision{
			Field: field.Name, Verdict: "accepted", ProposedValue: field.Value,
			ReviewerID: actorID, DecidedAt: at, Rationale: "accepted with the proposal",
		})
	}
	return out
}
