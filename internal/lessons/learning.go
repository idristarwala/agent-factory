package lessons

import (
	stdctx "context"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (s *Service) RecordFeedback(speaker, words string, lookingAt map[string]any, caseID, proposalID string, correction any) (model.Feedback, error) {
	return s.RecordFeedbackPin(speaker, words, lookingAt, caseID, proposalID, correction, false, "")
}

func (s *Service) RecordFeedbackPin(speaker, words string, lookingAt map[string]any, caseID, proposalID string, correction any, pin bool, pinReason string) (model.Feedback, error) {
	person, err := s.Host.Person(speaker)
	if err != nil {
		return model.Feedback{}, s.Host.Refuse("feedback", "unknown speaker")
	}
	if !canSubmitFeedback(person) {
		return model.Feedback{}, s.Host.Refuse("feedback", "the speaker lacks permission to submit feedback")
	}
	fb := model.Feedback{
		ID: ids.New("fb"), SpeakerID: speaker, OriginalWords: words, LookingAt: lookingAt,
		CaseID: caseID, ProposalID: proposalID, CreatedAt: s.Clock().NowISO(),
	}
	if err := s.Host.Save("feedback", fb.ID, fb); err != nil {
		return model.Feedback{}, err
	}
	if learning.AsksToWidenPower(words) {
		return s.AnswerFeedback(fb, model.FeedbackDeclined, "feedback cannot increase access, authority, spending, or freedom from review")
	}
	if learning.IsVague(words) {
		return s.AnswerFeedback(fb, model.FeedbackAsked, "the feedback is vague; a clearer statement is needed")
	}
	if caseID != "" && correction != nil {
		c, err := s.Host.GetCase(caseID)
		if err != nil {
			return fb, err
		}
		d, err := s.Host.GetDomain(c.DomainID)
		if err != nil {
			return fb, err
		}
		person, err := s.Host.Person(speaker)
		if err != nil {
			return fb, err
		}
		if hasAuthority(person, d, "decide") {
			if c.ProposalID != "" {
				if prop, propErr := s.Host.GetProposal(c.ProposalID); propErr == nil {
					s.Host.RecordAntiPrecedent(d, c, prop, speaker, words, prop.Answer)
				}
			}
			if err := s.ApplyHumanCorrection(c, d, speaker, words, correction, pin, pinReason); err != nil {
				return fb, err
			}
			return s.AnswerFeedback(s.AwaitRule(fb), model.FeedbackApplied, "authorized correction recorded as the accepted answer")
		}
		fb = s.AwaitRule(fb)
		return s.AnswerFeedback(fb, model.FeedbackHeld, "the speaker lacks authority; the correction was passed to someone who has it")
	}
	context := map[string]any{"case_id": caseID, "correction": correction}
	if lookingAt != nil {
		if domainID, ok := lookingAt["domain_id"]; ok && fmt.Sprint(domainID) != "" {
			context["domain_id"] = domainID
		}
	}
	return s.Interpret(fb.ID, context)
}

func (s *Service) ApplyHumanCorrection(c model.Case, d model.Domain, speaker, words string, correction any, pin bool, pinReason string) error {
	originalProposalID := c.ProposalID
	var answer any = strings.TrimSpace(fmt.Sprint(correction))
	if domainHasFields(d) {
		if m, ok := correction.(map[string]any); ok {
			parsed := map[string]any{"answer": m, "fields": correctionFields(m)}
			_, values, err := parseFieldProposals(d, parsed, nil)
			if err != nil {
				return s.Host.Refuse("feedback", err.Error())
			}
			answer = values
		} else if fmt.Sprint(correction) != "cannot_answer" {
			return s.Host.Refuse("feedback", "a multi-field correction needs a field map")
		}
	} else {
		text := strings.TrimSpace(fmt.Sprint(correction))
		if text == "" || text == "<nil>" {
			return s.Host.Refuse("feedback", "a correction needs the person's answer")
		}
		if text != "cannot_answer" && !contains(d.AllowedAnswers, text) {
			return s.Host.Refuse("feedback", "the corrected answer is not allowed")
		}
		answer = text
	}
	if c.Condition == model.CaseCompleted || c.Condition == model.CaseFailed || (c.DecisionID != "" && c.Condition != model.CaseInProgress) {
		if !c.Condition.Open() {
			if _, err := s.Host.Reopen(c.ID, "authorized correction"); err != nil {
				return err
			}
		}
		reloaded, err := s.Host.GetCase(c.ID)
		if err != nil {
			return err
		}
		c = reloaded
	}
	if c.SnapshotID == "" {
		if _, err := s.Host.Observe(c.ID, nil); err != nil {
			return err
		}
		reloaded, err := s.Host.GetCase(c.ID)
		if err != nil {
			return err
		}
		c = reloaded
	} else if raw, err := s.Store().Get("snapshot", c.SnapshotID); err != nil {
		return err
	} else if raw != nil {
		snap, err := decode[model.Snapshot](raw)
		if err != nil {
			return err
		}
		if snap.Frozen || snap.UsedByProposalID != "" {
			if _, err := s.Host.Observe(c.ID, nil); err != nil {
				return err
			}
			reloaded, err := s.Host.GetCase(c.ID)
			if err != nil {
				return err
			}
			c = reloaded
		}
	}
	prop, err := s.RecordCorrectionProposal(c, d, answer, words)
	if err != nil {
		return err
	}
	if _, err := s.Host.Check(prop.ID, nil); err != nil {
		return err
	}
	if _, err := s.Host.DecidePinned(prop.ID, speaker, "accept", words, "", nil, pin, first(pinReason, words)); err != nil {
		return err
	}
	got, err := s.Host.GetCase(c.ID)
	if err != nil {
		return err
	}
	if got.DecisionID == "" {
		return s.Host.Refuse("feedback", "the correction was not recorded as a decision")
	}
	raw, err := s.Store().Get("decision", got.DecisionID)
	if err != nil {
		return err
	}
	if raw == nil {
		return s.Host.Refuse("feedback", "the correction was not recorded as a decision")
	}
	dec, err := decode[model.Decision](raw)
	if err != nil {
		return err
	}
	if !answersEqual(dec.ConfirmedAnswer, answer) {
		return s.Host.Refuse("feedback", "the accepted answer does not match the person's correction")
	}
	s.AttributeCorrectionDrift(originalProposalID)
	return nil
}

func (s *Service) RecordCorrectionProposal(c model.Case, d model.Domain, answer any, words string) (model.Proposal, error) {
	if c.SnapshotID == "" {
		return model.Proposal{}, s.Host.Refuse("feedback", "a snapshot is required")
	}
	cfgID := d.CurrentConfigurationID
	if cfgID == "" {
		return model.Proposal{}, s.Host.Refuse("feedback", "the domain has no configuration")
	}
	cfg, err := s.Host.GetConfig(cfgID)
	if err != nil {
		return model.Proposal{}, err
	}
	facts, err := s.Host.SnapshotFacts(c.SnapshotID)
	if err != nil {
		return model.Proposal{}, err
	}
	rawSnap, err := s.Store().Get("snapshot", c.SnapshotID)
	if err != nil {
		return model.Proposal{}, err
	}
	if rawSnap == nil {
		return model.Proposal{}, s.Host.Refuse("feedback", "a snapshot is required")
	}
	snap, err := decode[model.Snapshot](rawSnap)
	if err != nil {
		return model.Proposal{}, err
	}
	cited := []string{}
	for _, fact := range facts {
		if fact.Sensitivity != model.SensitivitySecret {
			cited = append(cited, fact.ID)
		}
	}
	kind := model.AnswerGiven
	reason := ""
	if fmt.Sprint(answer) == "cannot_answer" {
		kind = model.AnswerCannotAnswer
		reason = first(words, "cannot answer")
	}
	var fields []model.FieldProposal
	if domainHasFields(d) && kind != model.AnswerCannotAnswer {
		parsed := map[string]any{"answer": answer, "fields": correctionFields(asMap(answer))}
		var values map[string]any
		var err error
		fields, values, err = parseFieldProposals(d, parsed, cited)
		if err != nil {
			return model.Proposal{}, s.Host.Refuse("feedback", err.Error())
		}
		answer = values
	}
	prop := model.Proposal{
		ID: ids.New("prop"), CaseID: c.ID, SnapshotID: snap.ID, ConfigurationID: cfg.ID,
		AnswerKind: kind, Answer: answer, Reasons: []string{"authorized human correction"},
		Doubt: 0, LessonIDs: []string{}, CitedEvidence: cited,
		Complete: true, CreatedAt: s.Clock().NowISO(), CannotAnswerReason: reason, Fields: fields,
	}
	snap.Frozen = true
	snap.UsedByProposalID = prop.ID
	if err := s.Host.Save("snapshot", snap.ID, snap); err != nil {
		return model.Proposal{}, err
	}
	if err := s.Host.Save("proposal", prop.ID, prop); err != nil {
		return model.Proposal{}, err
	}
	c.ProposalID = prop.ID
	c.ConfigurationID = cfg.ID
	c.UpdatedAt = s.Clock().NowISO()
	if err := s.Host.Save("case", c.ID, c); err != nil {
		return model.Proposal{}, err
	}
	s.Host.Event("correction", map[string]any{"proposal_id": prop.ID, "case_id": c.ID, "answer": answer})
	return prop, nil
}

func (s *Service) AnswerFeedback(fb model.Feedback, outcome model.FeedbackOutcome, reason string) (model.Feedback, error) {
	fb.Outcome = &outcome
	fb.OutcomeReason = reason
	if err := s.Host.Save("feedback", fb.ID, fb); err != nil {
		return fb, err
	}
	s.Host.Event("feedback", map[string]any{"feedback_id": fb.ID, "outcome": outcome, "reason": reason})
	return fb, nil
}

func (s *Service) Interpret(feedbackID string, context map[string]any) (model.Feedback, error) {
	raw, err := s.Store().Get("feedback", feedbackID)
	if err != nil {
		return model.Feedback{}, err
	}
	if raw == nil {
		return model.Feedback{}, s.Host.Refuse("Interpret", "unknown feedback")
	}
	fb, err := decode[model.Feedback](raw)
	if err != nil {
		return model.Feedback{}, err
	}
	if context == nil {
		context = map[string]any{}
	}
	readings := storedReadings(context)
	if len(readings) == 0 {
		readings = s.InterpretReadings(fb, context)
	}
	if unknown, fields := s.UnknownReadingField(fb, context, readings); unknown != "" && context["choice"] == nil {
		return s.AskFeedbackQuestion(fb, context, readings, learning.QuestionForUnknownField(unknown, fields))
	}
	if len(readings) > 1 && context["choice"] == nil {
		q := learning.QuestionFor(readings, fmt.Sprint(context["disagreeing_case"]))
		qid := ids.New("qst")
		if err := s.Host.Save("question", qid, map[string]any{
			"id": qid, "feedback_id": fb.ID, "question": q, "status": "open",
			"readings": readingsToMaps(readings), "context": context,
		}); err != nil {
			return model.Feedback{}, err
		}
		fb.OutcomeReason = q
		held, err := s.AnswerFeedback(fb, model.FeedbackAsked, q)
		if err != nil {
			return held, err
		}
		held.LookingAt = mergeLookingAt(held.LookingAt, map[string]any{"question_id": qid})
		if err := s.Host.Save("feedback", held.ID, held); err != nil {
			return held, err
		}
		return held, nil
	}
	idx := choiceIndex(context["choice"])
	if idx >= len(readings) {
		idx = 0
	}
	chosen := readings[idx]
	if unknown, fields := s.UnknownReadingField(fb, context, []learning.Reading{chosen}); unknown != "" {
		return s.AskFeedbackQuestion(fb, context, readings, learning.QuestionForUnknownField(unknown, fields))
	}
	if chosen.OneTime {
		return s.AnswerFeedback(fb, model.FeedbackApplied, "one-time correction; it will not become a lesson")
	}
	domainID, _ := context["domain_id"].(string)
	if domainID == "" && fb.CaseID != "" {
		c, _ := s.Host.GetCase(fb.CaseID)
		domainID = c.DomainID
	}
	if domainID == "" {
		return s.AnswerFeedback(fb, model.FeedbackHeld, "no domain context for a lesson")
	}
	person, err := s.Host.Person(fb.SpeakerID)
	if err != nil {
		return fb, s.Host.Refuse("feedback", "unknown speaker")
	}
	if !canSubmitFeedback(person) {
		return fb, s.Host.Refuse("feedback", "the speaker lacks permission to submit feedback")
	}
	lesson, err := s.CaptureLesson(domainID, chosen.Statement, speakerAuthority(person), fb.ID, chosen.Scope, "")
	if err != nil {
		return fb, err
	}
	lesson.Effect = chosen.Effect
	lesson.OriginCaseID = fb.CaseID
	lesson.Source, lesson.SourceActorID = model.RuleFeedback, fb.SpeakerID
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return fb, err
	}
	return s.AnswerFeedback(fb, model.FeedbackHeld, "lesson candidate captured; confirm the statement and scope")
}

func (s *Service) InterpretReadings(fb model.Feedback, context map[string]any) []learning.Reading {
	steward := s.Host.ProviderFor(providers.RoleSteward)
	if steward != nil && steward.Name() != "offline" {
		domainHint, _ := context["domain_id"].(string)
		if domainHint == "" && fb.CaseID != "" {
			if c, cerr := s.Host.GetCase(fb.CaseID); cerr == nil {
				domainHint = c.DomainID
			}
		}
		fields := s.DomainFieldNames(domainHint)
		if context["fields"] == nil && len(fields) > 0 {
			context["fields"] = fields
		}
		instructions := fb.OriginalWords
		if len(fields) > 0 {
			instructions = strings.TrimSpace(instructions + "\nUse only these domain field names: " + strings.Join(fields, ", ") + ". If the feedback names a field that is not in this list, ask which field was meant instead of inventing a lesson.")
		}
		resp, err := steward.Complete(stdctx.Background(), providers.Request{
			Purpose: "interpret", Instructions: s.Host.WithRolePrompt(domainHint, "steward", instructions),
			Snapshot:     map[string]any{"feedback": fb.OriginalWords, "context": context, "fields": fields},
			AnswerFields: fieldDocsFromNames(fields),
		})
		body := map[string]any{"role": "steward", "provider": steward.Name(), "model": providers.ModelOf(steward)}
		if usage := usageFields(resp.Usage); usage != nil {
			for k, v := range usage {
				body[k] = v
			}
		}
		s.Host.Event("model_call", body)
		domainID, _ := context["domain_id"].(string)
		if domainID == "" && fb.CaseID != "" {
			if c, cerr := s.Host.GetCase(fb.CaseID); cerr == nil {
				domainID = c.DomainID
			}
		}
		if domainID != "" {
			total := resp.Usage.TotalTokens
			if total == 0 {
				total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
			}
			_ = s.Store().RecordUsage(ids.New("use"), domainID, "steward", resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, 0, s.Clock().NowISO())
		}
		if domainID, _ := context["domain_id"].(string); domainID != "" {
			if d, derr := s.Host.GetDomain(domainID); derr == nil {
				_ = s.Host.SettleModelCall(d, "steward", "", d.UnitCosts["propose"], resp.Usage, err != nil)
			}
		} else if fb.CaseID != "" {
			if c, cerr := s.Host.GetCase(fb.CaseID); cerr == nil {
				if d, derr := s.Host.GetDomain(c.DomainID); derr == nil {
					_ = s.Host.SettleModelCall(d, "steward", "", d.UnitCosts["propose"], resp.Usage, err != nil)
				}
			}
		}
		if err == nil && resp.Parsed != nil {
			if readings := learning.ReadingsFromModel(resp.Parsed, fb.OriginalWords, context); len(readings) > 0 {
				return readings
			}
		}
	}
	return learning.ReadingsFor(fb.OriginalWords, context)
}

func (s *Service) CaptureLesson(domainID, statement, authority, origin string, scope map[string]any, kind model.LessonKind) (model.Lesson, error) {
	if learning.AsksToWidenPower(statement) {
		return model.Lesson{}, s.Host.Refuse("lesson", "a lesson cannot widen access or skip safeguards")
	}
	if scope == nil {
		scope = map[string]any{"kind": "unknown"}
	}
	lesson := model.Lesson{
		ID: ids.New("les"), DomainID: domainID, Statement: learning.ScrubPersonal(statement), Kind: kind, Scope: scope,
		OriginFeedbackID: origin, Authority: authority, State: model.LessonCaptured, Evidence: map[string]any{},
		RelatedLessonIDs: []string{}, CreatedAt: s.Clock().NowISO(), Provenance: "person", Owner: authority, Effect: map[string]any{},
	}
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return model.Lesson{}, err
	}
	s.SurfaceLessonConflicts(lesson)
	return lesson, nil
}

func (s *Service) ConfirmUnderstanding(lessonID, actorID, statement string, scope map[string]any) (model.Lesson, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return lesson, err
	}
	if !contains(person.Authorities, lesson.Authority) && !contains(person.Authorities, "owner") {
		return lesson, s.Host.Refuse("Interpret", "only the speaker or equal authority can confirm")
	}
	if err := learning.Transition(&lesson, model.LessonUnderstood); err != nil {
		return lesson, s.Host.Refuse("Interpret", err.Error())
	}
	before := lesson
	lesson.Statement = learning.ScrubPersonal(statement)
	lesson.Scope = scope
	lesson.UnderstoodBy = actorID
	if !sameRule(before, lesson) {
		// What was tested and reviewed was another rule.
		lesson.Impact, lesson.Review = nil, nil
	}
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	s.SurfaceLessonConflicts(lesson)
	return lesson, nil
}

func (s *Service) ClassifyLesson(lessonID, actorID string, kind model.LessonKind) (model.Lesson, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return lesson, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return lesson, err
	}
	if !hasAuthority(person, d, "policy") && !contains(person.Authorities, "policy") && !contains(person.Authorities, "owner") {
		return lesson, s.Host.Refuse("lesson", "calling something policy is itself a decision")
	}
	conflicts := learning.FindConflicts(lesson, s.PeerLessons(lesson))
	if len(conflicts) > 0 {
		if settled, _ := s.Store().Get("conflict", lesson.ID); settled != nil && fmt.Sprint(settled["status"]) == "settled" {
			if fmt.Sprint(settled["winner"]) != lesson.ID {
				return lesson, s.Host.Refuse("lesson", "a settled conflict selected a different lesson")
			}
		} else {
			settlement := learning.Settle(lesson, conflicts[0])
			lesson.RelatedLessonIDs = []string{conflicts[0].ID}
			if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
				return lesson, err
			}
			settlement["id"] = lesson.ID
			if err := s.Host.Save("conflict", lesson.ID, settlement); err != nil {
				return lesson, err
			}
			s.NotifyLessonConflict(lesson, conflicts[0], settlement)
			if ask, _ := settlement["ask_people"].(bool); ask || fmt.Sprint(settlement["winner"]) != lesson.ID {
				return lesson, s.Host.Refuse("lesson", "conflict brought to the people who own the lessons")
			}
			settlement["status"] = "settled"
			_ = s.Host.Save("conflict", lesson.ID, settlement)
		}
	}
	if err := learning.Transition(&lesson, model.LessonUnderAssessment); err != nil {
		return lesson, s.Host.Refuse("lesson", err.Error())
	}
	lesson.Kind = kind
	lesson.PolicyConfirmedBy = actorID
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	return lesson, nil
}

func (s *Service) ActiveLessons() []model.Lesson {
	all, _ := s.Host.FindField("lesson", "state", string(model.LessonActive))
	var out []model.Lesson
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err == nil && lesson.State == model.LessonActive {
			out = append(out, lesson)
		}
	}
	return out
}

// activeLessonsIn is the active lessons of one domain. A lesson never applies
// outside its domain, so it cannot conflict there.
func (s *Service) activeLessonsIn(domainID string) []model.Lesson {
	var out []model.Lesson
	for _, lesson := range s.ActiveLessons() {
		if lesson.DomainID == domainID {
			out = append(out, lesson)
		}
	}
	return out
}

func (s *Service) PeerLessons(candidate model.Lesson) []model.Lesson {
	all, _ := s.Host.FindDomain("lesson", candidate.DomainID)
	var out []model.Lesson
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || lesson.ID == candidate.ID {
			continue
		}
		switch lesson.State {
		case model.LessonActive, model.LessonUnderAssessment, model.LessonUnderstood, model.LessonOnTrial, model.LessonCaptured, model.LessonHeld:
			out = append(out, lesson)
		}
	}
	return out
}

func (s *Service) PrepareActivation(lessonID, actorID string, kind model.LessonKind) (model.Lesson, error) {
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	if lesson.State == model.LessonCaptured {
		if _, err := s.ConfirmUnderstanding(lessonID, actorID, lesson.Statement, lesson.Scope); err != nil {
			return lesson, err
		}
	}
	lesson, err = s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	if lesson.State == model.LessonUnderstood {
		return s.ClassifyLesson(lessonID, actorID, kind)
	}
	return lesson, nil
}

const defaultHeldOutMinCases = 3

type AssessOptions struct {
	HeldOut          bool
	HeldOutCaseIDs   []string
	IncludeProposed  bool
	DiscoveryRunID   string
	HypothesisCount  int
	RequireHoldout   bool
	ReviseHypothesis bool
	DiscoveryOnly    bool
	Resume           bool
	ReuseBaseline    bool
	Workers          int
	DisableEarlyStop bool
}

func (s *Service) AssessLesson(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	_ = baseline
	_ = candidate
	_ = identicalA
	_ = identicalB
	return s.AssessLessonHeldOut(lessonID, nil, nil, nil, nil, true)
}

func (s *Service) AssessLessonHeldOut(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, heldOut bool) (map[string]any, error) {
	_ = baseline
	_ = candidate
	_ = identicalA
	_ = identicalB
	_ = heldOut
	return s.AssessLessonWithOptions(lessonID, nil, nil, nil, nil, AssessOptions{HeldOut: true})
}

func (s *Service) AssessLessonWithOptions(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, opts AssessOptions) (map[string]any, error) {
	return s.AssessLessonWithOptionsCtx(s.gradedContext(), lessonID, baseline, candidate, identicalA, identicalB, opts)
}

func (s *Service) AssessLessonWithOptionsCtx(ctx stdctx.Context, lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, opts AssessOptions) (map[string]any, error) {
	_ = baseline
	_ = candidate
	_ = identicalA
	_ = identicalB
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	if lesson.State != model.LessonUnderAssessment {
		return nil, s.Host.Refuse("Assess", "only an understood lesson under assessment can be assessed")
	}
	opts.HeldOut = true
	replayedBase, replayedCand, replay, report, err := s.ReplayHeldOut(ctx, lesson, opts)
	excluded := report.Excluded
	if err != nil {
		return nil, err
	}
	origin := lesson.OriginCaseID
	if origin != "" && onlyOrigin(replayedBase, origin) {
		return nil, s.Host.Refuse("Assess", "the evidence includes only the case that the lesson came from")
	}
	ids := keys(replayedBase)
	family := lesson.FamilyID
	if family == "" && origin != "" {
		s.Host.RLock()
		family = s.Families()[origin]
		s.Host.RUnlock()
	}
	s.Host.RLock()
	kept := learning.ExcludeOrigin(ids, origin, s.Families(), family, s.FinalIDs())
	s.Host.RUnlock()
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	holdoutAudit := map[string]any{}
	if opts.RequireHoldout || lessonNeedsHoldout(lesson) {
		kept, holdoutAudit, err = s.Host.ApplyHoldout(lesson, kept, opts)
		if err != nil {
			return nil, err
		}
	}
	cfg, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	if len(kept) == 0 {
		reason := "cold start: no settled cases outside the origin"
		if opts.RequireHoldout || lessonNeedsHoldout(lesson) {
			reason = "insufficient holdout data"
		}
		if len(excluded) > 0 {
			reason = "held-out cases were excluded because evidence is missing"
		}
		result := map[string]any{
			"verdict": "inconclusive", "reason": reason,
			"repeats": learning.AssessRepeats, "replay": true, "configuration_id": cfg.ID,
			"lesson_fingerprint": learning.LessonFingerprint(lesson), "domain_fingerprint": learning.DomainFingerprint(d, cfg),
			"holdout": holdoutAudit, "excluded_missing_evidence": excludedMissingEvidence(excluded),
		}
		attachReplayReport(result, report, d, minHeldOutCases(opts))
		s.RecordJudge(lesson, result, 0)
		lesson.Evidence = result
		if err := s.SaveEvidence(lesson); err != nil {
			return nil, err
		}
		return result, nil
	}
	filteredBase := map[string][]float64{}
	filteredCand := map[string][]float64{}
	filteredReplay := map[string]any{}
	inScope := 0
	for _, id := range kept {
		if v, ok := replayedBase[id]; ok {
			filteredBase[id] = v
		}
		if v, ok := replayedCand[id]; ok {
			filteredCand[id] = v
		}
		if v, ok := replay[id]; ok {
			filteredReplay[id] = v
		}
		if c, err := s.Host.GetCase(id); err == nil {
			facts, _ := s.Host.SnapshotFactsCtx(ctx, c.SnapshotID)
			if s.Host.LessonApplies(lesson, c.ID, facts) {
				inScope++
			}
		}
	}
	if lesson.Kind == model.LessonPolicy {
		result := s.AssessPolicyLesson(ctx, lesson, d, cfg, filteredBase, filteredCand, filteredReplay, inScope, minHeldOutCases(opts))
		attachReplayReport(result, report, d, minHeldOutCases(opts))
		if len(excluded) > 0 {
			result["excluded_missing_evidence"] = excludedMissingEvidence(excluded)
		}
		lesson.Evidence = result
		if err := s.SaveEvidence(lesson); err != nil {
			return nil, err
		}
		s.Host.Event("assess", map[string]any{"lesson_id": lesson.ID, "verdict": result["verdict"], "replay": true, "kind": "policy"})
		return result, nil
	}
	result, err := learning.AssessPairs(filteredBase, filteredCand, learning.AssessRepeats)
	if err != nil {
		return nil, err
	}
	odd, even := splitHalfRuns(filteredBase)
	paired := learning.PairedGainAndHarm(filteredBase, filteredCand, odd, even)
	result["noise_harm"] = paired["noise_harm"]
	result["configuration_id"] = cfg.ID
	result["lesson_fingerprint"] = learning.LessonFingerprint(lesson)
	result["domain_fingerprint"] = learning.DomainFingerprint(d, cfg)
	result["replay"] = true
	result["replay_cases"] = filteredReplay
	result["baseline"] = filteredBase
	result["candidate"] = filteredCand
	result["in_scope_held_out"] = inScope
	s.RecordJudge(lesson, result, len(filteredBase))
	result["held_out"] = true
	result["held_out_cases"] = len(filteredBase)
	result["lesson_id"] = lesson.ID
	result["field_harm"] = learning.FieldHarmFromReplay(d, filteredReplay)
	if field, _ := lesson.Scope["field"].(string); field != "" {
		result["lesson_field"] = field
		if harm, ok := result["field_harm"].(map[string]any); ok {
			result["lesson_field_harm"] = harm[field]
		}
	}
	if len(holdoutAudit) > 0 {
		result["holdout"] = holdoutAudit
	}
	if len(excluded) > 0 {
		result["excluded_missing_evidence"] = excludedMissingEvidence(excluded)
	}
	runID := first(opts.DiscoveryRunID, lesson.DiscoveryRunID)
	s.Host.ApplyFamilyCorrection(result, runID, opts.HypothesisCount)
	ApplyNonRegressionVerdict(result, inScope, minHeldOutCases(opts), s.Host.HarmPolicy(d, lesson.Kind), harmCasesFromReplay(result))
	attachReplayReport(result, report, d, minHeldOutCases(opts))
	s.Host.AttachMatchedControls(d, lesson, result)
	lesson.Evidence = result
	if err := s.SaveEvidence(lesson); err != nil {
		return nil, err
	}
	s.Host.Event("assess", map[string]any{"lesson_id": lesson.ID, "verdict": result["verdict"], "replay": true})
	return result, nil
}

func splitHalfRuns(baseline map[string][]float64) (map[string][]float64, map[string][]float64) {
	odd := map[string][]float64{}
	even := map[string][]float64{}
	for id, runs := range baseline {
		if len(runs) < 2 {
			continue
		}
		for i, score := range runs {
			if i%2 == 0 {
				even[id] = append(even[id], score)
			} else {
				odd[id] = append(odd[id], score)
			}
		}
	}
	return odd, even
}

func (s *Service) AssessPolicyLesson(ctx stdctx.Context, lesson model.Lesson, d model.Domain, cfg model.Configuration, baseline, candidate map[string][]float64, replay map[string]any, inScope, minCases int) map[string]any {
	outHarm, inFlips := 0.0, []string{}
	outCases := 0
	for id, rowRaw := range replay {
		row := asMap(rowRaw)
		c, err := s.Host.GetCase(id)
		if err != nil {
			continue
		}
		facts, _ := s.Host.SnapshotFactsCtx(ctx, c.SnapshotID)
		baseAnswers := anySlice(row["baseline_answers"])
		candAnswers := anySlice(row["candidate_answers"])
		flipped := false
		if len(baseAnswers) > 0 && len(candAnswers) > 0 && !answersEqual(baseAnswers[0], candAnswers[0]) {
			flipped = true
		}
		if s.Host.LessonApplies(lesson, c.ID, facts) {
			if flipped {
				inFlips = append(inFlips, id)
			}
			continue
		}
		outCases++
		if flipped {
			outHarm++
		}
	}
	harm := 0.0
	if outCases > 0 {
		harm = outHarm / float64(outCases)
	}
	verdict := "inconclusive"
	reason := "policy assessment needs in-scope held-out cases"
	policy := s.Host.HarmPolicy(d, model.LessonPolicy)
	if outHarm > 0 && policy.Strict {
		verdict = "failed"
		reason = "policy replay found out-of-scope regressions"
	} else if outHarm > 0 && learning.HarmUpperBound(int(outHarm), outCases) > policy.MaxHarmRate {
		verdict = "failed"
		reason = "policy replay found out-of-scope harm above the declared tolerance"
	} else if inScope >= minCases {
		verdict = learning.VerdictNoRegressions
		reason = "policy lesson produced no out-of-scope regressions"
		if outHarm > 0 {
			verdict = learning.VerdictBoundedHarm
			reason = "policy replay found out-of-scope regressions within the declared tolerance"
		}
	}
	return map[string]any{
		"verdict": verdict, "reason": reason, "repeats": learning.AssessRepeats, "replay": true,
		"configuration_id": cfg.ID, "lesson_fingerprint": learning.LessonFingerprint(lesson),
		"domain_fingerprint": learning.DomainFingerprint(d, cfg), "replay_cases": replay,
		"baseline": baseline, "candidate": candidate, "held_out": true, "held_out_cases": len(baseline),
		"in_scope_held_out": inScope, "out_of_scope_harm": harm, "out_of_scope_flips": outHarm, "in_scope_flipped": inFlips,
		"h_max": d.HMax, "kind": "policy",
		"field_harm": learning.FieldHarmFromReplay(d, replay),
	}
}

func attachReplayReport(result map[string]any, report ReplayReport, d model.Domain, minCases int) {
	result["missing_cases"] = report.MissingCount
	result["missing_case_ids"] = report.Missing
	result["replay_cost_usd"] = report.CostUSD
	result["expected_cost_usd"] = report.ExpectedCostUSD
	result["replay_workers"] = report.Workers
	result["early_stopped"] = report.EarlyStopped
	result["replay_resumed"] = report.Resumed
	result["baseline_reused"] = report.BaselineReused
	result["replay_stopped"] = report.Stopped
	if report.Stopped {
		result["verdict"] = "inconclusive"
		result["reason"] = first(report.StopReason, "replay stopped before every held-out case finished")
		return
	}
	eligible := report.Eligible
	if eligible <= 0 {
		eligible = report.Completed + report.MissingCount
	}
	tooMany := report.MissingCount > 0 && (report.Completed < minCases || float64(report.MissingCount)/float64(eligible) > replayMaxMissingRate(d))
	if tooMany {
		result["verdict"] = "inconclusive"
		result["reason"] = fmt.Sprintf("too many held-out cases are missing (%d of %d)", report.MissingCount, eligible)
	}
}

func padReplayAnswers(answers []any, runs int) []any {
	if runs < 1 || len(answers) == 0 {
		return answers
	}
	for len(answers) < runs {
		answers = append(answers, answers[len(answers)-1])
	}
	return answers
}

func minHeldOutCases(opts AssessOptions) int {
	if len(opts.HeldOutCaseIDs) > 0 {
		return 1
	}
	return defaultHeldOutMinCases
}

func ApplyNonRegressionVerdict(result map[string]any, evaluated, minCases int, policy learning.HarmPolicy, degradedCases []learning.HarmCase) {
	improved := int(asFloat(result["fixed"]))
	degraded := int(asFloat(result["broken"]))
	result["improved"] = improved
	result["degraded"] = degraded
	result["evaluated"] = evaluated
	pValue := asFloat(result["adjusted_p_value"])
	if pValue == 0 && result["adjusted_p_value"] == nil {
		pValue = asFloat(result["p_value"])
	}
	if !learning.ValidPValue(asFloat(result["p_value"])) || !learning.ValidPValue(pValue) {
		result["verdict"] = "failed"
		result["reason"] = "invalid p-value"
		return
	}
	if evaluated < minCases {
		result["verdict"] = "inconclusive"
		result["reason"] = "not enough in-scope held-out cases"
		return
	}
	judge := judgeVerdict(result)
	if judge == "reject" || judge == "needs_revision" {
		return
	}
	decision := learning.EvaluateHarm(improved, degraded, evaluated, pValue, asFloat(result["harm"]), asFloat(result["noise_harm"]), degradedCases, policy)
	result["harm_policy"] = decision.Policy
	result["harm_rate"] = decision.HarmRate
	result["harm_upper"] = decision.HarmUpper
	result["max_observed_harm"] = decision.MaxObserved
	result["degraded_cases"] = decision.DegradedCases
	result["critical_regressions"] = decision.CriticalCount
	if !decision.Pass {
		result["verdict"] = decision.Verdict
		result["reason"] = decision.Reason
		return
	}
	if improved > 0 && pValue <= policy.Alpha {
		result["verdict"] = decision.Verdict
		result["non_regression"] = true
		result["reason"] = decision.Reason
		return
	}
	if improved > 0 {
		result["verdict"] = "inconclusive"
		result["reason"] = "gain is not significant at alpha 0.05"
		return
	}
	result["verdict"] = decision.Verdict
	result["non_regression"] = true
	result["reason"] = "zero_regression_policy_maintenance"
}

func (s *Service) HeldOutCaseEligible(c model.Case, opts AssessOptions) bool {
	explicit := len(opts.HeldOutCaseIDs) > 0
	if c.DecisionID != "" {
		decRaw, _ := s.Store().Get("decision", c.DecisionID)
		if decRaw == nil {
			return explicit || opts.IncludeProposed
		}
		dec, err := decode[model.Decision](decRaw)
		if err != nil {
			return false
		}
		if dec.Verdict == "accept" && !dec.ByAgent() {
			return true
		}
		return explicit || opts.IncludeProposed
	}
	return explicit || opts.IncludeProposed
}

func (s *Service) PreviewActivation(lessonID string, settled map[string]any, candidateRuns map[string][]any, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	return s.PreviewActivationCtx(s.gradedContext(), lessonID, settled, candidateRuns, baseline, candidate, identicalA, identicalB)
}

func (s *Service) PreviewActivationCtx(ctx stdctx.Context, lessonID string, settled map[string]any, candidateRuns map[string][]any, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	_ = ctx
	_ = settled
	_ = candidateRuns
	_ = baseline
	_ = candidate
	_ = identicalA
	_ = identicalB
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	if reason := s.AssessmentFresh(lesson, d, cfg); reason != "" {
		return nil, s.Host.Refuse("Preview", reason)
	}
	if err := s.CompletePreviewReplay(ctx, lesson, d, cfg); err != nil {
		return nil, err
	}
	lesson, err = s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	replay := asMap(lesson.Evidence["replay_cases"])
	var changed []string
	var details []map[string]any
	runsNeeded := d.DecisionChangeRuns
	if runsNeeded < 1 {
		runsNeeded = 5
	}
	caseIDs := make([]string, 0, len(replay))
	for caseID := range replay {
		caseIDs = append(caseIDs, caseID)
	}
	sort.Strings(caseIDs)
	for _, caseID := range caseIDs {
		row := asMap(replay[caseID])
		if row == nil {
			continue
		}
		answers := padReplayAnswers(anySlice(row["candidate_answers"]), runsNeeded)
		baseAnswers := padReplayAnswers(anySlice(row["baseline_answers"]), runsNeeded)
		if len(answers) < runsNeeded || len(baseAnswers) < runsNeeded {
			continue
		}
		changedNow, err := learning.DecisionChanged(baseAnswers, answers, runsNeeded)
		if err != nil || !changedNow {
			continue
		}
		before, _ := learning.MajorityAnswer(baseAnswers, runsNeeded)
		after, _ := learning.MajorityAnswer(answers, runsNeeded)
		truth := row["ground_truth"]
		changed = append(changed, caseID)
		details = append(details, map[string]any{
			"case_id": caseID, "before": before, "after": after, "ground_truth": truth,
			"outcome": learning.DecisionOutcome(before, after, truth),
		})
	}
	base := floatMap(lesson.Evidence["baseline"])
	cand := floatMap(lesson.Evidence["candidate"])
	odd, even := splitHalfRuns(base)
	paired := learning.PairedGainAndHarm(base, cand, odd, even)
	preview := map[string]any{
		"lesson_id": lessonID, "changed_settled_decisions": changed, "changed_decisions": details,
		"harm":       paired["harm"],
		"noise_harm": paired["noise_harm"], "delta": paired["delta"], "h_max": d.HMax,
		"source": "assessment", "configuration_id": cfg.ID,
		"lesson_fingerprint": lesson.Evidence["lesson_fingerprint"],
		"out_of_scope_harm":  lesson.Evidence["out_of_scope_harm"],
		"in_scope_flipped":   lesson.Evidence["in_scope_flipped"],
	}
	if err := s.Host.Save("activation_preview", lessonID, preview); err != nil {
		return nil, err
	}
	return preview, nil
}

// completePreviewReplay fills held-out cases that assessment skipped after an
// early stop, so the owner still sees every settled decision that would change.
func (s *Service) CompletePreviewReplay(ctx stdctx.Context, lesson model.Lesson, d model.Domain, cfg model.Configuration) error {
	if lesson.Evidence == nil {
		return nil
	}
	replay := asMap(lesson.Evidence["replay_cases"])
	if replay == nil {
		replay = map[string]any{}
	}
	eligible, truths, _, err := s.EligibleReplayCases(lesson, AssessOptions{HeldOut: true})
	if err != nil {
		return err
	}
	missing := false
	for _, c := range eligible {
		if _, ok := replay[c.ID]; !ok {
			missing = true
			break
		}
	}
	if !missing {
		return nil
	}
	base := floatMap(lesson.Evidence["baseline"])
	cand := floatMap(lesson.Evidence["candidate"])
	reserve := s.ReplayCallReserve(d)
	for _, c := range eligible {
		if _, ok := replay[c.ID]; ok {
			continue
		}
		truth := truths[c.ID]
		var baseRuns, candRuns []float64
		var baseAnswers, candAnswers []any
		cached := s.StoredBaselineAnswers(lesson)[c.ID]
		for i := 0; i < learning.AssessRepeats; i++ {
			var baseAnswer any
			if len(cached) > i {
				baseAnswer = cached[i]
			} else {
				answer, _, _, callErr := s.ReplayPaidAnswer(ctx, d, c, cfg, nil, reserve)
				if callErr != nil {
					return callErr
				}
				baseAnswer = answer
			}
			candAnswer, _, _, callErr := s.ReplayPaidAnswer(ctx, d, c, cfg, &lesson, reserve)
			if callErr != nil {
				return callErr
			}
			baseAnswers = append(baseAnswers, baseAnswer)
			candAnswers = append(candAnswers, candAnswer)
			baseRuns = append(baseRuns, ScoreAgainstTruth(d, baseAnswer, truth))
			candRuns = append(candRuns, ScoreAgainstTruth(d, candAnswer, truth))
		}
		base[c.ID] = baseRuns
		cand[c.ID] = candRuns
		replay[c.ID] = map[string]any{
			"ground_truth": truth, "baseline_answers": baseAnswers, "candidate_answers": candAnswers,
			"baseline_scores": baseRuns, "candidate_scores": candRuns,
			"field_diffs": replayFieldDiffs(d, candAnswers, truth),
			"in_scope":    s.ReplayCaseInScope(ctx, lesson, c),
		}
	}
	lesson.Evidence["replay_cases"] = replay
	lesson.Evidence["baseline"] = base
	lesson.Evidence["candidate"] = cand
	lesson.Evidence["held_out_cases"] = len(base)
	return s.SaveEvidence(lesson)
}

// saveEvidence stores what an assessment found. Someone may have changed the
// lesson while it ran; then the evidence is about something else.
func (s *Service) SaveEvidence(assessed model.Lesson) error {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(assessed.ID)
	if err != nil {
		return err
	}
	if lesson.State != assessed.State || !sameRule(lesson, assessed) {
		return s.Host.Refuse("Assess", "the lesson changed while it was assessed")
	}
	lesson.Evidence = assessed.Evidence
	return s.Host.Save("lesson", lesson.ID, lesson)
}

func (s *Service) ActivateLesson(lessonID, actorID string, consented []string) (model.Configuration, error) {
	return s.ActivateLessonForce(lessonID, actorID, consented, false)
}

func (s *Service) ActivateLessonForce(lessonID, actorID string, consented []string, force bool) (model.Configuration, error) {
	return s.ActivateLessonForceReason(lessonID, actorID, consented, force, "")
}

func (s *Service) ActivateLessonForceReason(lessonID, actorID string, consented []string, force bool, overrideReason string) (model.Configuration, error) {
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return model.Configuration{}, s.Host.Refuse("Activate", "unknown lesson")
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return model.Configuration{}, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.Configuration{}, err
	}
	if !hasAuthority(person, d, "decide") {
		return model.Configuration{}, s.Host.Refuse("Activate", "activation needs someone with authority")
	}
	if lesson.Kind == model.LessonPolicy && !overrideAuthority(person) {
		return model.Configuration{}, s.Host.Refuse("Activate", "policy lesson activation needs a policy or owner actor")
	}
	if learning.AsksToWidenPower(lesson.Statement) {
		return model.Configuration{}, s.Host.Refuse("Activate", "activation cannot widen access")
	}
	current, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return model.Configuration{}, err
	}
	if reason := s.AssessmentFresh(lesson, d, current); reason != "" {
		return model.Configuration{}, s.Host.Refuse("Activate", reason)
	}
	preview, _ := s.Store().Get("activation_preview", lessonID)
	if preview == nil {
		return model.Configuration{}, s.Host.Refuse("Activate", "before activation, changed settled decisions and measured harm must be shown")
	}
	if fmt.Sprint(preview["source"]) != "assessment" {
		return model.Configuration{}, s.Host.Refuse("Activate", "activation preview must come from the system assessment")
	}
	changed := stringSlice(preview["changed_settled_decisions"])
	consent := map[string]bool{}
	for _, id := range consented {
		consent[id] = true
	}
	if lesson.State != model.LessonUnderAssessment {
		return model.Configuration{}, s.Host.Refuse("Activate", "lesson is not ready for activation")
	}
	if conflicts := learning.FindConflicts(lesson, s.activeLessonsIn(lesson.DomainID)); len(conflicts) > 0 {
		return model.Configuration{}, s.Host.Refuse("Activate", "it conflicts with an active lesson")
	}
	overridden := ""
	if !force {
		if reason := ActivationBlockReason(lesson); reason != "" {
			s.Host.Event("refusal", map[string]any{"operation": "Activate", "reason": reason})
			return model.Configuration{}, errs.NewConflict(reason)
		}
	} else {
		if strings.TrimSpace(overrideReason) == "" {
			return model.Configuration{}, s.Host.Refuse("Activate", "override activation requires a non-empty override_reason")
		}
		if !overrideAuthority(person) {
			return model.Configuration{}, s.Host.Refuse("Activate", "override activation needs owner or policy authority")
		}
		overridden = strings.ToLower(fmt.Sprint(lesson.Evidence["verdict"]))
		if judge := judgeVerdict(lesson.Evidence); judge != "" {
			overridden = overridden + "/" + judge
		}
	}
	for _, id := range changed {
		if !consent[id] {
			return model.Configuration{}, s.Host.Refuse("Activate", "settled decisions would change and have not been accepted")
		}
	}
	if len(changed) > 0 && !overrideAuthority(person) {
		return model.Configuration{}, s.Host.Refuse("Activate", "consented_case_ids require a policy or owner actor")
	}
	if lesson.Kind != model.LessonPolicy && asFloat(preview["harm"]) > d.HMax {
		return model.Configuration{}, s.Host.Refuse("Activate", "measured harm is above the domain limit")
	}
	if lesson.Kind == model.LessonPolicy && asFloat(lesson.Evidence["out_of_scope_harm"]) > d.HMax {
		return model.Configuration{}, s.Host.Refuse("Activate", "out-of-scope harm is above the domain limit")
	}
	if !force {
		score, passed := ReplicationScoreFromVerdict(fmt.Sprint(lesson.Evidence["verdict"]))
		gate, gateErr := s.RequireReplication(lesson.DomainID, "lesson", lesson.ID, score, passed)
		if gateErr != nil {
			return model.Configuration{}, gateErr
		}
		_ = gate
	}
	// The checks above can replay cases, which takes long. Nothing they judged may
	// have changed since.
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	checked := lesson
	if lesson, err = s.Host.GetLesson(lessonID); err != nil {
		return model.Configuration{}, err
	}
	if d, err = s.Host.GetDomain(lesson.DomainID); err != nil {
		return model.Configuration{}, err
	}
	if lesson.State != checked.State || !sameRule(lesson, checked) || d.CurrentConfigurationID != current.ID {
		return model.Configuration{}, s.Host.Refuse("Activate", "the lesson or the domain changed during the checks; try again")
	}
	lesson.Evidence = checked.Evidence
	lessons := append(append([]string{}, current.ActiveLessonIDs...), lesson.ID)
	cfg := s.Host.NewConfiguration(d, &current, lessons)
	lesson.State = model.LessonActive
	lesson.Learned = true
	lesson.ConfigurationID = cfg.ID
	lesson.ActivatedBy = actorID
	if force {
		lesson.OverrideReason = strings.TrimSpace(overrideReason)
		lesson.OverriddenVerdict = overridden
	}
	d.CurrentConfigurationID = cfg.ID
	if err := s.Store().ActivateConfiguration(d, lesson, cfg); err != nil {
		return cfg, err
	}
	for _, id := range changed {
		if consent[id] {
			_, _ = s.Host.Reopen(id, "consent to a changed decision reopens it")
		}
	}
	event := map[string]any{"lesson_id": lesson.ID, "configuration_id": cfg.ID, "activated_by": actorID}
	if force {
		event["override_reason"] = lesson.OverrideReason
		event["overridden_verdict"] = lesson.OverriddenVerdict
		event["force"] = true
	}
	s.Host.Event("activate", event)
	return cfg, nil
}

func (s *Service) WithdrawLesson(lessonID, actorID string) (map[string]any, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return nil, err
	}
	if !hasAuthority(person, d, "decide") {
		return nil, s.Host.Refuse("withdraw", "withdrawal needs someone with authority")
	}
	current, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	var remaining []string
	for _, id := range current.ActiveLessonIDs {
		if id != lessonID {
			remaining = append(remaining, id)
		}
	}
	cfg := s.Host.NewConfiguration(d, &current, remaining)
	lesson.State = model.LessonClosed
	d.CurrentConfigurationID = cfg.ID
	if err := s.Store().ActivateConfiguration(d, lesson, cfg); err != nil {
		return nil, err
	}
	var flaggedProps, flaggedActs, used []string
	usages, err := s.Store().ListLessonUsage(lessonID)
	if err != nil {
		return nil, err
	}
	for _, usage := range usages {
		switch usage.SubjectKind {
		case "proposal":
			prop, getErr := s.Host.GetProposal(usage.SubjectID)
			if getErr != nil {
				continue
			}
			c, _ := s.Host.GetCase(prop.CaseID)
			if c.DecisionID != "" {
				used = append(used, c.DecisionID)
			}
			if c.Condition.Open() {
				prop.Flagged = true
				prop.FlagReason = "a lesson it used was withdrawn"
				if err := s.Host.Save("proposal", prop.ID, prop); err != nil {
					return nil, err
				}
				flaggedProps = append(flaggedProps, prop.ID)
			}
		case "action":
			action, getErr := s.Host.GetAction(usage.SubjectID)
			if getErr != nil {
				continue
			}
			flagged, err := s.Host.Store().FlagUnsentAction(action.ID, "a lesson it used was withdrawn")
			if err != nil {
				return nil, err
			}
			if flagged {
				flaggedActs = append(flaggedActs, action.ID)
			}
		}
	}
	result := map[string]any{"configuration_id": cfg.ID, "flagged_proposals": flaggedProps, "flagged_actions": flaggedActs, "decisions_that_used_it": used}
	s.Host.Event("withdraw_lesson", result)
	return result, nil
}

func (s *Service) PauseLesson(lessonID, actorID string) (map[string]any, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return nil, err
	}
	if !hasAuthority(person, d, "decide") {
		return nil, s.Host.Refuse("Pause", "pause needs someone with authority")
	}
	if err := learning.Transition(&lesson, model.LessonPaused); err != nil {
		return nil, s.Host.Refuse("Pause", err.Error())
	}
	current, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	var remaining []string
	for _, id := range current.ActiveLessonIDs {
		if id != lessonID {
			remaining = append(remaining, id)
		}
	}
	cfg := s.Host.NewConfiguration(d, &current, remaining)
	d.CurrentConfigurationID = cfg.ID
	lesson.Learned = false
	if err := s.Store().ActivateConfiguration(d, lesson, cfg); err != nil {
		return nil, err
	}
	return map[string]any{"configuration_id": cfg.ID}, nil
}

func (s *Service) StartTrial(lessonID string, caseIDs []string) (model.Lesson, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	if err := learning.Transition(&lesson, model.LessonOnTrial); err != nil {
		return lesson, s.Host.Refuse("trial", err.Error())
	}
	lesson.TrialCaseIDs = caseIDs
	lesson.Learned = false
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	return lesson, nil
}

func (s *Service) HoldLesson(lessonID, reason string) (model.Lesson, error) {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return lesson, err
	}
	if err := learning.Transition(&lesson, model.LessonHeld); err != nil {
		return lesson, s.Host.Refuse("hold", err.Error())
	}
	if lesson.Evidence == nil {
		lesson.Evidence = map[string]any{}
	}
	lesson.Evidence["held_reason"] = reason
	if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	return lesson, nil
}

func (s *Service) Diagnose(domainID string, failed []string) (model.Gap, error) {
	if len(failed) < 2 {
		return model.Gap{}, s.Host.Refuse("Diagnose", "one failure is not a pattern")
	}
	var signals []string
	for _, id := range failed {
		c, err := s.Host.GetCase(id)
		if err != nil {
			return model.Gap{}, err
		}
		if c.FailureReason != "" {
			signals = append(signals, c.FailureReason)
		}
		if c.SnapshotID != "" {
			facts, _ := s.Host.SnapshotFacts(c.SnapshotID)
			for _, fact := range facts {
				if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
					signals = append(signals, "unknown")
				}
			}
		}
	}
	gap := model.Gap{ID: ids.New("gap"), DomainID: domainID, ExampleCaseIDs: failed, SuspectedMissing: learning.ClassifyGap(signals), CreatedAt: s.Clock().NowISO()}
	if err := s.Host.Save("gap", gap.ID, gap); err != nil {
		return model.Gap{}, err
	}
	return gap, nil
}

func (s *Service) EvidenceStillCounts(lessonID, configurationID string) bool {
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return false
	}
	assessed, _ := lesson.Evidence["configuration_id"].(string)
	return assessed == configurationID
}

func onlyOrigin(baseline map[string][]float64, origin string) bool {
	if len(baseline) == 0 {
		return false
	}
	for id := range baseline {
		if id != origin {
			return false
		}
	}
	return true
}

func keys(m map[string][]float64) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (s *Service) AnswerQuestion(questionID, actorID string, choice int) (model.Feedback, error) {
	raw, _ := s.Store().Get("question", questionID)
	if raw == nil {
		all, _ := s.Host.ListKind("question")
		for _, item := range all {
			if fmt.Sprint(item["feedback_id"]) == questionID || fmt.Sprint(item["id"]) == questionID {
				raw = item
				break
			}
		}
	}
	if raw == nil {
		return model.Feedback{}, s.Host.Refuse("AnswerQuestion", "unknown question")
	}
	if status, _ := raw["status"].(string); status == "answered" {
		return model.Feedback{}, s.Host.Refuse("AnswerQuestion", "question is already answered")
	}
	feedbackID, _ := raw["feedback_id"].(string)
	if feedbackID == "" {
		feedbackID = questionID
	}
	context := asMap(raw["context"])
	if context == nil {
		context = map[string]any{}
	}
	context["choice"] = float64(choice)
	context["readings"] = raw["readings"]
	if actorID != "" {
		if _, err := s.Host.Person(actorID); err != nil {
			return model.Feedback{}, err
		}
	}
	fb, err := s.Interpret(feedbackID, context)
	if err != nil {
		return fb, err
	}
	raw["status"] = "answered"
	raw["choice"] = choice
	raw["answered_by"] = actorID
	id, _ := raw["id"].(string)
	if id == "" {
		id = questionID
	}
	if err := s.Host.Save("question", id, raw); err != nil {
		return fb, err
	}
	s.Host.Event("answer_question", map[string]any{"question_id": id, "feedback_id": feedbackID, "choice": choice})
	return fb, nil
}

func (s *Service) SettleConflict(conflictID, actorID, winner, reason string) (map[string]any, error) {
	raw, err := s.Store().Get("conflict", conflictID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, s.Host.Refuse("conflict", "unknown conflict")
	}
	if err := s.Host.RequireDecideAuthority(actorID, "conflict"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(winner) == "" {
		return nil, s.Host.Refuse("conflict", "a winning lesson is required")
	}
	if _, err := s.Host.GetLesson(winner); err != nil {
		return nil, err
	}
	// Act on the rules first: a choice that could not be carried out stays open.
	if err := s.Host.SettleRules(raw, winner, actorID, reason); err != nil {
		return nil, err
	}
	raw["winner"] = winner
	raw["ask_people"] = false
	raw["settled_by"] = actorID
	raw["settle_reason"] = reason
	raw["status"] = "settled"
	raw["id"] = conflictID
	if err := s.Host.Save("conflict", conflictID, raw); err != nil {
		return nil, err
	}
	s.Host.Event("settle_conflict", map[string]any{"conflict_id": conflictID, "winner": winner, "actor_id": actorID})
	return raw, nil
}

func storedReadings(context map[string]any) []learning.Reading {
	if context == nil {
		return nil
	}
	return readingsFromAny(context["readings"])
}

func readingsFromAny(v any) []learning.Reading {
	switch t := v.(type) {
	case []learning.Reading:
		return t
	case []any:
		var out []learning.Reading
		for _, item := range t {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			scope, _ := m["scope"].(map[string]any)
			effect, _ := m["effect"].(map[string]any)
			oneTime, _ := m["one_time"].(bool)
			out = append(out, learning.Reading{
				Statement: fmt.Sprint(m["statement"]), Scope: scope, Effect: effect, OneTime: oneTime,
			})
		}
		return out
	default:
		return nil
	}
}

func (s *Service) AskFeedbackQuestion(fb model.Feedback, context map[string]any, readings []learning.Reading, q string) (model.Feedback, error) {
	qid := ids.New("qst")
	if err := s.Host.Save("question", qid, map[string]any{
		"id": qid, "feedback_id": fb.ID, "question": q, "status": "open",
		"readings": readingsToMaps(readings), "context": context,
	}); err != nil {
		return model.Feedback{}, err
	}
	fb.OutcomeReason = q
	held, err := s.AnswerFeedback(fb, model.FeedbackAsked, q)
	if err != nil {
		return held, err
	}
	held.LookingAt = mergeLookingAt(held.LookingAt, map[string]any{"question_id": qid})
	if err := s.Host.Save("feedback", held.ID, held); err != nil {
		return held, err
	}
	return held, nil
}

func (s *Service) UnknownReadingField(fb model.Feedback, context map[string]any, readings []learning.Reading) (string, []string) {
	domainID, _ := context["domain_id"].(string)
	if domainID == "" && fb.CaseID != "" {
		if c, err := s.Host.GetCase(fb.CaseID); err == nil {
			domainID = c.DomainID
		}
	}
	fields := s.DomainFieldNames(domainID)
	if len(fields) == 0 {
		return "", fields
	}
	for _, reading := range readings {
		if unknown := learning.UnknownLessonField(reading, fields); unknown != "" {
			return unknown, fields
		}
	}
	return "", fields
}

func (s *Service) DomainFieldNames(domainID string) []string {
	if domainID == "" {
		return nil
	}
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return nil
	}
	return learning.DomainFieldNames(d)
}

func fieldDocsFromNames(fields []string) []map[string]any {
	if len(fields) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(fields))
	for _, name := range fields {
		out = append(out, map[string]any{"name": name})
	}
	return out
}

func readingsToMaps(readings []learning.Reading) []map[string]any {
	out := make([]map[string]any, 0, len(readings))
	for _, r := range readings {
		out = append(out, map[string]any{
			"statement": r.Statement, "scope": r.Scope, "effect": r.Effect, "one_time": r.OneTime,
		})
	}
	return out
}

func mergeLookingAt(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func choiceIndex(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	default:
		return 0
	}
}

func ActivationBlockReason(lesson model.Lesson) string {
	if lesson.Evidence == nil {
		return "activation requires a fresh assessment of the current lesson and domain configuration"
	}
	verdict := strings.ToLower(fmt.Sprint(lesson.Evidence["verdict"]))
	if verdict == "<nil>" {
		verdict = ""
	}
	if verdict == "" {
		return "activation requires a fresh assessment of the current lesson and domain configuration"
	}
	if !learning.PassingAssessment(verdict) {
		if verdict != "inconclusive" && verdict != "failed" && verdict != "fail" && verdict != "against" {
			return "lesson assessment is " + verdict + "; activation requires a passing assessment unless force is set"
		}
	}
	switch verdict {
	case "inconclusive", "failed", "fail", "against":
		return "lesson assessment is " + verdict + "; activation requires a passing assessment unless force is set"
	}
	if raw, ok := lesson.Evidence["p_value"]; ok && !learning.ValidPValue(asFloat(raw)) {
		return "lesson assessment has an invalid p-value; activation is refused"
	}
	if raw, ok := lesson.Evidence["adjusted_p_value"]; ok && !learning.ValidPValue(asFloat(raw)) {
		return "lesson assessment has an invalid adjusted p-value; activation is refused"
	}
	judge := judgeVerdict(lesson.Evidence)
	switch judge {
	case "reject", "needs_revision", "undetermined":
		return "judge verdict is " + judge + "; activation requires a passing judge verdict unless force is set"
	}
	return ""
}

func judgeVerdict(evidence map[string]any) string {
	if v, ok := evidence["judge_verdict"].(string); ok && v != "" {
		return strings.ToLower(v)
	}
	notes := asMap(evidence["judge_notes"])
	if notes == nil {
		return ""
	}
	if v, ok := notes["verdict"].(string); ok {
		return strings.ToLower(v)
	}
	return ""
}
