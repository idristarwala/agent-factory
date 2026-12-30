package engine

import (
	"context"
	"fmt"
	"sync"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const replayWorkers = 4

func (f *Factory) replayHeldOut(ctx context.Context, lesson model.Lesson, opts AssessOptions) (map[string][]float64, map[string][]float64, map[string]any, []map[string]any, error) {
	baseline := map[string][]float64{}
	candidate := map[string][]float64{}
	replay := map[string]any{}
	var excluded []map[string]any
	wanted := map[string]bool{}
	for _, id := range opts.HeldOutCaseIDs {
		if id != "" {
			wanted[id] = true
		}
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cost := d.UnitCosts["propose"]
	if cost == 0 {
		cost = 1
	}
	reservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer func() {
		_ = f.settleModelCall(d, "worker", reservation, cost, providers.Usage{}, false)
	}()
	var eligible []model.Case
	truths := map[string]any{}
	cases, _ := f.listKind("case")
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != lesson.DomainID {
			continue
		}
		if lesson.OriginCaseID != "" && c.ID == lesson.OriginCaseID {
			continue
		}
		if opts.DiscoveryOnly {
			if split, splitErr := f.EnsureHoldoutSplit(lesson.DomainID); splitErr == nil {
				part := split.PartitionOf(c.ID)
				if part == learning.PartitionValidation || part == learning.PartitionTest {
					continue
				}
			}
		}
		if len(wanted) > 0 && !wanted[c.ID] {
			continue
		}
		if !f.heldOutCaseEligible(c, opts) {
			continue
		}
		if missing, reason := f.caseEvidenceMissing(ctx, c); missing {
			excluded = append(excluded, map[string]any{"case_id": c.ID, "reason": reason})
			continue
		}
		truth, ok := f.groundTruth(c, opts)
		if !ok {
			continue
		}
		eligible = append(eligible, c)
		truths[c.ID] = truth
	}
	workers := replayWorkers
	if workers > len(eligible) && len(eligible) > 0 {
		workers = len(eligible)
	}
	if workers < 1 {
		workers = 1
	}
	progress := model.ReplayProgress{
		ID: ids.New("rpl"), LessonID: lesson.ID, DomainID: lesson.DomainID, Total: len(eligible),
		Workers: workers, Status: "running", StartedAt: f.Clock.NowISO(), UpdatedAt: f.Clock.NowISO(),
	}
	_ = f.save("replay_progress", progress.ID, progress)
	_ = f.save("replay_progress", lesson.ID, progress)

	type caseResult struct {
		id     string
		base   []float64
		cand   []float64
		replay map[string]any
		err    error
	}
	jobs := make(chan model.Case)
	results := make(chan caseResult, len(eligible))
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				workerRes, resErr := f.ReserveBudget(d.ID, cost)
				if resErr != nil {
					results <- caseResult{id: c.ID, err: resErr}
					continue
				}
				truth := truths[c.ID]
				var baseRuns, candRuns []float64
				var baseAnswers, candAnswers []any
				var runErr error
				for i := 0; i < learning.AssessRepeats; i++ {
					baseAnswer, err := f.replayAnswer(ctx, c, d, cfg, nil)
					if err != nil {
						runErr = err
						break
					}
					candAnswer, err := f.replayAnswer(ctx, c, d, cfg, &lesson)
					if err != nil {
						runErr = err
						break
					}
					baseAnswers = append(baseAnswers, baseAnswer)
					candAnswers = append(candAnswers, candAnswer)
					baseRuns = append(baseRuns, scoreAgainstTruth(d, baseAnswer, truth))
					candRuns = append(candRuns, scoreAgainstTruth(d, candAnswer, truth))
				}
				_ = f.settleModelCall(d, "worker", workerRes, cost, providers.Usage{}, runErr != nil)
				if runErr != nil {
					results <- caseResult{id: c.ID, err: runErr}
					continue
				}
				results <- caseResult{
					id: c.ID, base: baseRuns, cand: candRuns,
					replay: map[string]any{
						"ground_truth": truth, "baseline_answers": baseAnswers, "candidate_answers": candAnswers,
						"baseline_scores": baseRuns, "candidate_scores": candRuns,
						"field_diffs": replayFieldDiffs(d, candAnswers, truth),
						"in_scope":    f.replayCaseInScope(ctx, lesson, c),
					},
				}
			}
		}()
	}
	go func() {
		for _, c := range eligible {
			jobs <- c
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	var firstErr error
	for result := range results {
		progress.Completed++
		progress.UpdatedAt = f.Clock.NowISO()
		if result.err != nil {
			progress.Failed++
			if firstErr == nil {
				firstErr = result.err
			}
		} else {
			baseline[result.id] = result.base
			candidate[result.id] = result.cand
			replay[result.id] = result.replay
			f.mu.Lock()
			f.AssessUse[result.id]++
			f.mu.Unlock()
			f.persistGovernance()
		}
		_ = f.save("replay_progress", progress.ID, progress)
		_ = f.save("replay_progress", lesson.ID, progress)
	}
	progress.Status = "completed"
	if firstErr != nil {
		progress.Status = "failed"
	}
	progress.FinishedAt = f.Clock.NowISO()
	progress.UpdatedAt = progress.FinishedAt
	_ = f.save("replay_progress", progress.ID, progress)
	_ = f.save("replay_progress", lesson.ID, progress)
	if firstErr != nil {
		return nil, nil, nil, excludedMissingEvidence(excluded), firstErr
	}
	return baseline, candidate, replay, excludedMissingEvidence(excluded), nil
}

func (f *Factory) replayCaseInScope(ctx context.Context, lesson model.Lesson, c model.Case) bool {
	facts, _ := f.snapshotFacts(ctx, c.SnapshotID)
	return f.lessonApplies(lesson, c.ID, facts)
}

func replayFieldDiffs(d model.Domain, answers []any, truth any) []map[string]any {
	if len(answers) == 0 {
		return nil
	}
	if domainHasFields(d) {
		return learning.StructuralFieldDiffs(answers[len(answers)-1], truth)
	}
	return learning.StructuralFieldDiffs(answers[len(answers)-1], truth)
}

func (f *Factory) ReplayProgressFor(lessonID string) (model.ReplayProgress, error) {
	raw, err := f.Store.Get("replay_progress", lessonID)
	if err != nil {
		return model.ReplayProgress{}, err
	}
	if raw == nil {
		return model.ReplayProgress{}, f.refuse("Assess", "no replay progress is recorded for this lesson")
	}
	return decode[model.ReplayProgress](raw)
}

func (f *Factory) replayAnswer(ctx context.Context, c model.Case, d model.Domain, cfg model.Configuration, candidate *model.Lesson) (any, error) {
	facts, err := f.snapshotFacts(ctx, c.SnapshotID)
	if err != nil {
		return nil, err
	}
	applicable := f.applicableLessons(ctx, cfg, c.ID, facts)
	if candidate != nil && f.lessonApplies(*candidate, c.ID, facts) {
		applicable = append(applicable, *candidate)
	}
	lessons := make([]string, 0, len(applicable))
	for _, item := range applicable {
		lessons = append(lessons, item.Statement)
	}
	images := f.caseImages(c)
	_, memorySnippets := f.retrieveDecisionMemory(ctx, c, d, facts)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "input": c.Input, "images": images,
		"tool_traces": readOnlyToolTraces(c.ToolTraces), "decision_memory": memorySnippets,
	}
	req := providers.Request{
		Instructions: redact.Text(cfg.Instructions), Snapshot: asMap(redact.Value(snapshotDoc)),
		Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
		AnswerFields: answerFieldDocs(d), Images: providerImages(images), DecisionMemory: memorySnippets,
	}
	resp, err := f.complete(d, req, facts, lessons)
	if err != nil {
		return nil, err
	}
	if resp.Failed {
		return nil, f.refuse("Assess", first(resp.FailureReason, "model service failed during replay"))
	}
	if resp.Parsed == nil || resp.Parsed["answer"] == nil {
		return nil, f.refuse("Assess", "replay produced an incomplete answer")
	}
	answer := resp.Parsed["answer"]
	answer, _ = f.applyLessonList(c.ID, facts, answer, applicable)
	if domainHasFields(d) && fmt.Sprint(answer) != "cannot_answer" {
		resp.Parsed["answer"] = answer
		_, values, err := parseFieldProposals(d, resp.Parsed, stringSlice(resp.Parsed["cited_evidence"]))
		if err != nil {
			return nil, f.refuse("Assess", err.Error())
		}
		return values, nil
	}
	return answer, nil
}

func (f *Factory) applyLessonList(caseID string, facts []model.Evidence, answer any, lessons []model.Lesson) (any, []string) {
	current := answer
	live := f.liveWorker()
	abstain := fmt.Sprint(answer) == "cannot_answer" && incompleteEvidence(facts)
	ordered := settleLessonOrder(lessons)
	applied := make([]string, 0, len(ordered))
	for _, lesson := range ordered {
		if !f.lessonApplies(lesson, caseID, facts) {
			continue
		}
		applied = append(applied, lesson.ID)
		if live {
			continue
		}
		if effect, ok := lesson.Effect["fields"]; ok && effect != nil {
			current = mergeFixedFieldEffect(current, effect)
			continue
		}
		if effect, ok := lesson.Effect["answer"]; ok && effect != nil && !learning.HasNumericAdjustment(lesson.Effect) {
			current = effect
		}
	}
	current, _ = applyNumericLessonAdjustments(current, ordered, applied)
	if live && abstain {
		return "cannot_answer", applied
	}
	return current, applied
}

func readOnlyToolTraces(traces []model.ToolTrace) []model.ToolTrace {
	out := make([]model.ToolTrace, 0, len(traces))
	for _, trace := range traces {
		if trace.IsError {
			continue
		}
		out = append(out, trace)
	}
	return out
}

func settleLessonOrder(lessons []model.Lesson) []model.Lesson {
	out := append([]model.Lesson{}, lessons...)
	sortLessonsByID(out)
	kept := make([]model.Lesson, 0, len(out))
	skip := map[string]bool{}
	for i := 0; i < len(out); i++ {
		if skip[out[i].ID] {
			continue
		}
		winner := out[i]
		for j := i + 1; j < len(out); j++ {
			if skip[out[j].ID] {
				continue
			}
			if !learning.ScopesOverlap(winner.Scope, out[j].Scope) {
				continue
			}
			if !learning.EffectsConflict(winner.Effect, out[j].Effect) && !learning.StatementsConflict(winner.Statement, out[j].Statement) {
				continue
			}
			settled := learning.Settle(winner, out[j])
			if ask, _ := settled["ask_people"].(bool); ask {
				skip[winner.ID] = true
				skip[out[j].ID] = true
				winner = model.Lesson{}
				break
			}
			id, _ := settled["winner"].(string)
			if id == out[j].ID {
				skip[winner.ID] = true
				winner = out[j]
			} else {
				skip[out[j].ID] = true
			}
		}
		if winner.ID != "" && !skip[winner.ID] {
			kept = append(kept, winner)
		}
	}
	return kept
}

func sortLessonsByID(lessons []model.Lesson) {
	for i := 0; i < len(lessons); i++ {
		for j := i + 1; j < len(lessons); j++ {
			if lessons[j].ID < lessons[i].ID {
				lessons[i], lessons[j] = lessons[j], lessons[i]
			}
		}
	}
}

func (f *Factory) groundTruth(c model.Case, opts AssessOptions) (any, bool) {
	if c.DecisionID != "" {
		raw, _ := f.Store.Get("decision", c.DecisionID)
		if raw != nil {
			dec, err := decode[model.Decision](raw)
			if err == nil {
				if dec.ConfirmedAnswer != nil {
					return dec.ConfirmedAnswer, true
				}
				if dec.Verdict == "accept" && c.ProposalID != "" {
					prop, err := f.getProposal(c.ProposalID)
					if err == nil {
						return prop.Answer, true
					}
				}
			}
		}
	}
	if (opts.IncludeProposed || len(opts.HeldOutCaseIDs) > 0) && c.ProposalID != "" {
		prop, err := f.getProposal(c.ProposalID)
		if err == nil {
			return prop.Answer, true
		}
	}
	return nil, false
}

func scoreAgainstTruth(d model.Domain, answer, truth any) float64 {
	kind := model.AnswerGiven
	if fmt.Sprint(answer) == "cannot_answer" {
		kind = model.AnswerCannotAnswer
	}
	correctIsPerson := fmt.Sprint(truth) == "person"
	if domainHasFields(d) {
		if kind == model.AnswerCannotAnswer || correctIsPerson {
			return learning.ScoreAnswer(kind, fmt.Sprint(answer), fmt.Sprint(truth), d.CannotAnswerScore, d.PersonMustDecideScore, correctIsPerson)
		}
		got, _ := asStructuredMap(answer)
		want, _ := asStructuredMap(truth)
		if len(want) == 0 {
			if answersEqual(answer, truth) {
				return 1
			}
			return 0
		}
		if learning.NumericScoringEnabled(d) {
			score, _ := learning.MixFieldScores(d, got, want)
			return score
		}
		matched := 0
		for _, field := range d.AnswerFields {
			if scalarEqual(got[field.Name], want[field.Name]) {
				matched++
			}
		}
		return float64(matched) / float64(len(d.AnswerFields))
	}
	if learning.NumericScoringEnabled(d) {
		return learning.ScoreAnswerConfigured(d, "", kind, answer, truth, d.CannotAnswerScore, d.PersonMustDecideScore, correctIsPerson)
	}
	return learning.ScoreAnswer(kind, fmt.Sprint(answer), fmt.Sprint(truth), d.CannotAnswerScore, d.PersonMustDecideScore, correctIsPerson)
}

func (f *Factory) assessmentFresh(lesson model.Lesson, d model.Domain, cfg model.Configuration) string {
	if lesson.Evidence == nil || lesson.Evidence["verdict"] == nil || fmt.Sprint(lesson.Evidence["verdict"]) == "" {
		return "activation requires a fresh assessment of the current lesson and domain configuration"
	}
	if replay, _ := lesson.Evidence["replay"].(bool); !replay {
		return "activation requires a system-run replay assessment"
	}
	if got, _ := lesson.Evidence["lesson_fingerprint"].(string); got == "" || got != learning.LessonFingerprint(lesson) {
		return "assessment is stale relative to the current lesson content"
	}
	if got, _ := lesson.Evidence["domain_fingerprint"].(string); got == "" || got != learning.DomainFingerprint(d, cfg) {
		return "assessment is stale relative to the current domain configuration"
	}
	if assessed, _ := lesson.Evidence["configuration_id"].(string); assessed != "" && assessed != cfg.ID {
		return "evidence belongs to a configuration; reassess after the configuration changed"
	}
	return ""
}

func overrideAuthority(person model.Person) bool {
	return contains(person.Authorities, "owner") || contains(person.Authorities, "policy")
}

func (f *Factory) recordJudge(lesson model.Lesson, result map[string]any, cases int) {
	judge := f.ProviderFor(providers.RoleJudge)
	if judge == nil {
		return
	}
	resp, err := judge.Complete(context.Background(), providers.Request{
		Purpose: "assess", Instructions: f.withRolePrompt(lesson.DomainID, "judge", lesson.Statement),
		Snapshot: map[string]any{"lesson_id": lesson.ID, "baseline_cases": cases, "replay": result["replay_cases"]},
	})
	body := map[string]any{"role": "judge", "provider": judge.Name(), "model": providers.ModelOf(judge)}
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
	_ = f.Store.RecordUsage(ids.New("use"), lesson.DomainID, "judge", resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, 0, f.Clock.NowISO())
	if d, derr := f.getDomain(lesson.DomainID); derr == nil {
		_ = f.settleModelCall(d, "judge", "", d.UnitCosts["propose"], resp.Usage, err != nil)
	}
	result["judge_provider"] = judge.Name()
	result["judge_model"] = providers.ModelOf(judge)
	if err == nil && resp.Parsed != nil {
		result["judge_notes"] = resp.Parsed
	}
}
