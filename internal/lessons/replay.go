package lessons

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	replayWorkers         = 4
	defaultMaxMissingRate = 0.2
	earlyStopMinCases     = 8
	replayAnswerAttempts  = 2
)

type ReplayReport struct {
	Missing         []string
	MissingCount    int
	Eligible        int
	Completed       int
	Stopped         bool
	StopReason      string
	EarlyStopped    bool
	CostUSD         float64
	Usage           providers.Usage
	ExpectedCostUSD float64
	ExpectedCalls   int
	Workers         int
	BaselineReused  bool
	Resumed         bool
	Excluded        []map[string]any
}

type ReplayCheckpoint struct {
	LessonID          string               `json:"lesson_id"`
	LessonFingerprint string               `json:"lesson_fingerprint"`
	DomainFingerprint string               `json:"domain_fingerprint"`
	ConfigurationID   string               `json:"configuration_id"`
	Baseline          map[string][]float64 `json:"baseline"`
	Candidate         map[string][]float64 `json:"candidate"`
	Replay            map[string]any       `json:"replay"`
	Missing           []string             `json:"missing"`
	Status            string               `json:"status"`
	CostUSD           float64              `json:"cost_usd"`
	Usage             providers.Usage      `json:"usage"`
}

func replayWorkerCount(d model.Domain, opts AssessOptions, eligible int) int {
	workers := d.Replay.Workers
	if opts.Workers > 0 {
		workers = opts.Workers
	}
	if workers <= 0 {
		workers = replayWorkers
	}
	if eligible > 0 && workers > eligible {
		workers = eligible
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

func replayMaxMissingRate(d model.Domain) float64 {
	if d.Replay.MaxMissingRate > 0 {
		return d.Replay.MaxMissingRate
	}
	return defaultMaxMissingRate
}

func replayEarlyStopEnabled(d model.Domain, opts AssessOptions) bool {
	if opts.DisableEarlyStop {
		return false
	}
	if d.Replay.EarlyStop != nil {
		return *d.Replay.EarlyStop
	}
	return true
}

func (s *Service) ReplayCallReserve(d model.Domain) float64 {
	tokens := d.Replay.EstimateTokensPerCall
	if tokens <= 0 {
		tokens = 512
	}
	usage := providers.Usage{PromptTokens: tokens / 2, CompletionTokens: tokens - tokens/2, TotalTokens: tokens}
	fallback := 0.0
	if s.Host.LiveWorker() {
		fallback = d.UnitCosts["propose"]
		if fallback <= 0 {
			fallback = 0.01
		}
	}
	cost := usageCostModel(d, usage, fallback, providers.ModelOf(s.Host.ProviderFor("worker")))
	if cost <= 0 {
		return fallback
	}
	return cost
}

func (s *Service) EstimateLessonReplay(lessonID string, opts AssessOptions) (map[string]any, error) {
	lesson, err := s.Host.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	eligible, _, _, err := s.EligibleReplayCases(lesson, opts)
	if err != nil {
		return nil, err
	}
	n, _, _ := s.ReplicationPolicy(d)
	calls := len(eligible) * learning.AssessRepeats * 2
	replicationCalls := n * len(eligible) * learning.AssessRepeats
	perCall := s.ReplayCallReserve(d)
	expected := float64(calls) * perCall
	return map[string]any{
		"lesson_id": lesson.ID, "domain_id": d.ID, "cases": len(eligible),
		"repeats": learning.AssessRepeats, "workers": replayWorkerCount(d, opts, len(eligible)),
		"expected_calls": calls, "expected_replication_calls": replicationCalls,
		"expected_cost_usd": expected, "expected_replication_cost_usd": float64(replicationCalls) * perCall,
		"per_call_cost_usd": perCall, "baseline_reused_on_replication": true,
	}, nil
}

func (s *Service) EligibleReplayCases(lesson model.Lesson, opts AssessOptions) ([]model.Case, map[string]any, []map[string]any, error) {
	wanted := map[string]bool{}
	for _, id := range opts.HeldOutCaseIDs {
		if id != "" {
			wanted[id] = true
		}
	}
	var eligible []model.Case
	truths := map[string]any{}
	var excluded []map[string]any
	cases, _ := s.Host.ListKind("case")
	ctx := s.gradedContext()
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != lesson.DomainID {
			continue
		}
		if lesson.OriginCaseID != "" && c.ID == lesson.OriginCaseID {
			continue
		}
		if opts.DiscoveryOnly {
			if split, splitErr := s.Host.EnsureHoldoutSplit(lesson.DomainID); splitErr == nil {
				part := split.PartitionOf(c.ID)
				if part == learning.PartitionValidation || part == learning.PartitionTest {
					continue
				}
			}
		}
		if len(wanted) > 0 && !wanted[c.ID] {
			continue
		}
		if !s.HeldOutCaseEligible(c, opts) {
			continue
		}
		if missing, reason := s.Host.CaseEvidenceMissing(ctx, c); missing {
			excluded = append(excluded, map[string]any{"case_id": c.ID, "reason": reason})
			continue
		}
		truth, ok := s.GroundTruth(c, opts)
		if !ok {
			continue
		}
		eligible = append(eligible, c)
		truths[c.ID] = truth
	}
	return eligible, truths, excluded, nil
}

func (s *Service) ReplayHeldOut(ctx context.Context, lesson model.Lesson, opts AssessOptions) (map[string][]float64, map[string][]float64, map[string]any, ReplayReport, error) {
	report := ReplayReport{}
	baseline := map[string][]float64{}
	candidate := map[string][]float64{}
	replay := map[string]any{}
	d, err := s.Host.GetDomain(lesson.DomainID)
	if err != nil {
		return nil, nil, nil, report, err
	}
	cfg, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, nil, nil, report, err
	}
	eligible, truths, excluded, err := s.EligibleReplayCases(lesson, opts)
	if err != nil {
		return nil, nil, nil, report, err
	}
	report.Excluded = excludedMissingEvidence(excluded)
	workers := replayWorkerCount(d, opts, len(eligible))
	estimate, _ := s.EstimateLessonReplay(lesson.ID, opts)
	expectedCost := asFloat(estimate["expected_cost_usd"])
	report.Eligible = len(eligible)
	report.Workers = workers
	report.ExpectedCostUSD = expectedCost
	report.ExpectedCalls = int(asFloat(estimate["expected_calls"]))

	lessonFP := learning.LessonFingerprint(lesson)
	domainFP := learning.DomainFingerprint(d, cfg)
	if ckpt, ok := s.LoadReplayCheckpoint(lesson.ID, lessonFP, domainFP, cfg.ID); ok && (opts.Resume || ckpt.Status == "stopped" || ckpt.Status == "running") {
		for id, scores := range ckpt.Baseline {
			baseline[id] = append([]float64{}, scores...)
		}
		for id, scores := range ckpt.Candidate {
			candidate[id] = append([]float64{}, scores...)
		}
		for id, row := range ckpt.Replay {
			replay[id] = row
		}
		report.CostUSD = ckpt.CostUSD
		report.Usage = ckpt.Usage
		report.Resumed = true
	}
	reusedBaseline := map[string][]any{}
	if opts.ReuseBaseline {
		if stored := s.StoredBaselineAnswers(lesson); len(stored) > 0 {
			reusedBaseline = stored
			report.BaselineReused = true
		}
	}

	progress := model.ReplayProgress{
		ID: ids.New("rpl"), LessonID: lesson.ID, DomainID: lesson.DomainID, Total: len(eligible),
		Workers: workers, Status: "running", StartedAt: s.Clock().NowISO(), UpdatedAt: s.Clock().NowISO(),
		ExpectedCostUSD: expectedCost, CostUSD: report.CostUSD, Resumed: report.Resumed,
		Completed: len(baseline),
	}
	_ = s.Host.Save("replay_progress", progress.ID, progress)
	_ = s.Host.Save("replay_progress", lesson.ID, progress)

	pending := make([]model.Case, 0, len(eligible))
	for _, c := range eligible {
		if _, ok := baseline[c.ID]; ok && len(candidate[c.ID]) >= learning.AssessRepeats {
			continue
		}
		pending = append(pending, c)
	}

	type caseResult struct {
		id      string
		base    []float64
		cand    []float64
		replay  map[string]any
		missing bool
		stopped bool
		reason  string
		cost    float64
		usage   providers.Usage
	}
	jobs := make(chan model.Case)
	results := make(chan caseResult, len(pending)+1)
	var wg sync.WaitGroup
	var stop atomic.Bool
	var stopReason atomic.Value
	early := replayEarlyStopEnabled(d, opts)
	reserve := s.ReplayCallReserve(d)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if stop.Load() || ctx.Err() != nil {
					results <- caseResult{id: c.ID, stopped: true, reason: first(fmt.Sprint(stopReason.Load()), "replay stopped")}
					continue
				}
				truth := truths[c.ID]
				var baseRuns, candRuns []float64
				var baseAnswers, candAnswers []any
				var caseCost float64
				var caseUsage providers.Usage
				cached := reusedBaseline[c.ID]
				missing := false
				stopped := false
				reason := ""
				for i := 0; i < learning.AssessRepeats; i++ {
					if stop.Load() || ctx.Err() != nil {
						stopped = true
						reason = first(fmt.Sprint(stopReason.Load()), "replay stopped")
						break
					}
					var baseAnswer any
					if len(cached) > i {
						baseAnswer = cached[i]
					} else {
						answer, usage, cost, callErr := s.ReplayPaidAnswer(ctx, d, c, cfg, nil, reserve)
						caseUsage = addUsageToProvider(caseUsage, usage)
						caseCost += cost
						if callErr != nil {
							if isBudgetStop(callErr) {
								stopped = true
								reason = "replay stopped at the spending limit"
								stop.Store(true)
								stopReason.Store(reason)
							} else {
								missing = true
								reason = callErr.Error()
							}
							break
						}
						baseAnswer = answer
					}
					candAnswer, usage, cost, callErr := s.ReplayPaidAnswer(ctx, d, c, cfg, &lesson, reserve)
					caseUsage = addUsageToProvider(caseUsage, usage)
					caseCost += cost
					if callErr != nil {
						if isBudgetStop(callErr) {
							stopped = true
							reason = "replay stopped at the spending limit"
							stop.Store(true)
							stopReason.Store(reason)
						} else {
							missing = true
							reason = callErr.Error()
						}
						break
					}
					baseAnswers = append(baseAnswers, baseAnswer)
					candAnswers = append(candAnswers, candAnswer)
					baseRuns = append(baseRuns, ScoreAgainstTruth(d, baseAnswer, truth))
					candRuns = append(candRuns, ScoreAgainstTruth(d, candAnswer, truth))
				}
				if stopped {
					results <- caseResult{id: c.ID, stopped: true, reason: reason, cost: caseCost, usage: caseUsage}
					continue
				}
				if missing || len(baseRuns) < learning.AssessRepeats || len(candRuns) < learning.AssessRepeats {
					results <- caseResult{id: c.ID, missing: true, reason: reason, cost: caseCost, usage: caseUsage}
					continue
				}
				results <- caseResult{
					id: c.ID, base: baseRuns, cand: candRuns, cost: caseCost, usage: caseUsage,
					replay: map[string]any{
						"ground_truth": truth, "baseline_answers": baseAnswers, "candidate_answers": candAnswers,
						"baseline_scores": baseRuns, "candidate_scores": candRuns,
						"field_diffs": replayFieldDiffs(d, candAnswers, truth),
						"in_scope":    s.ReplayCaseInScope(ctx, lesson, c),
					},
				}
			}
		}()
	}
	go func() {
		for _, c := range pending {
			if stop.Load() {
				break
			}
			jobs <- c
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()

	missing := []string{}
	for result := range results {
		progress.UpdatedAt = s.Clock().NowISO()
		report.CostUSD += result.cost
		report.Usage = addUsageToProvider(report.Usage, result.usage)
		progress.CostUSD = report.CostUSD
		if result.stopped {
			if report.EarlyStopped && ctx.Err() == nil {
				// The cases already scored settle the result, so the ones that
				// were cut short do not make it inconclusive.
				continue
			}
			report.Stopped = true
			if report.StopReason == "" {
				report.StopReason = result.reason
			}
			continue
		}
		progress.Completed++
		if result.missing {
			progress.Failed++
			progress.Missing++
			missing = append(missing, result.id)
			continue
		}
		baseline[result.id] = result.base
		candidate[result.id] = result.cand
		replay[result.id] = result.replay
		s.Host.Lock()
		s.AssessUse()[result.id]++
		s.Host.Unlock()
		s.Host.PersistGovernance()
		if early && !report.Stopped && len(baseline) >= earlyStopMinCases {
			fixed, broken, unchanged := pairCounts(baseline, candidate)
			remaining := len(eligible) - len(baseline) - len(missing)
			if remaining < 0 {
				remaining = 0
			}
			if learning.ReplayOutcomeDetermined(fixed, broken, unchanged, remaining) || learning.HarmAlreadyExceeds(broken, len(baseline), remaining, d.HMax) {
				report.EarlyStopped = true
				stop.Store(true)
				stopReason.Store("replay stopped early because the result is already clear")
			}
		}
		_ = s.Host.Save("replay_progress", progress.ID, progress)
		_ = s.Host.Save("replay_progress", lesson.ID, progress)
		s.SaveReplayCheckpoint(lesson, lessonFP, domainFP, cfg.ID, baseline, candidate, replay, missing, "running", report)
	}
	report.Missing = missing
	report.MissingCount = len(missing)
	report.Completed = len(baseline)
	status := "completed"
	if report.Stopped {
		status = "stopped"
	}
	progress.Status = status
	progress.Missing = report.MissingCount
	progress.EarlyStopped = report.EarlyStopped
	progress.CostUSD = report.CostUSD
	progress.FinishedAt = s.Clock().NowISO()
	progress.UpdatedAt = progress.FinishedAt
	_ = s.Host.Save("replay_progress", progress.ID, progress)
	_ = s.Host.Save("replay_progress", lesson.ID, progress)
	s.SaveReplayCheckpoint(lesson, lessonFP, domainFP, cfg.ID, baseline, candidate, replay, missing, status, report)
	return baseline, candidate, replay, report, nil
}

func pairCounts(baseline, candidate map[string][]float64) (fixed, broken, unchanged int) {
	for id, beforeRuns := range baseline {
		afterRuns := candidate[id]
		if len(beforeRuns) == 0 || len(afterRuns) == 0 {
			continue
		}
		before, after := 0.0, 0.0
		for _, score := range beforeRuns {
			before += score
		}
		for _, score := range afterRuns {
			after += score
		}
		before /= float64(len(beforeRuns))
		after /= float64(len(afterRuns))
		if after > before {
			fixed++
		} else if after < before {
			broken++
		} else {
			unchanged++
		}
	}
	return fixed, broken, unchanged
}

func isBudgetStop(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "spending") || strings.Contains(strings.ToLower(err.Error()), "budget")
}

func (s *Service) ReplayPaidAnswer(ctx context.Context, d model.Domain, c model.Case, cfg model.Configuration, candidate *model.Lesson, reserve float64) (any, providers.Usage, float64, error) {
	reservation := ""
	if reserve > 0 {
		id, err := s.Host.ReserveBudget(d.ID, reserve)
		if err != nil {
			return nil, providers.Usage{}, 0, err
		}
		reservation = id
	}
	answer, usage, err := s.ReplayAnswerUsage(ctx, c, d, cfg, candidate)
	fallback := 0.0
	if s.Host.LiveWorker() && usage.TotalTokens == 0 && usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
		fallback = d.UnitCosts["propose"]
	}
	cost := usageCostModel(d, usage, fallback, providers.ModelOf(s.Host.ProviderFor("worker")))
	if reservation != "" {
		_ = s.Host.SettleModelCall(d, "worker", reservation, fallback, usage, err != nil)
	} else if cost > 0 {
		_ = s.Host.SettleModelCall(d, "worker", "", fallback, usage, err != nil)
	}
	return answer, usage, cost, err
}

func (s *Service) StoredBaselineAnswers(lesson model.Lesson) map[string][]any {
	out := map[string][]any{}
	if lesson.Evidence == nil {
		return out
	}
	replay := asMap(lesson.Evidence["replay_cases"])
	for id, raw := range replay {
		row := asMap(raw)
		answers := anySlice(row["baseline_answers"])
		if len(answers) >= learning.AssessRepeats {
			out[id] = answers
		}
	}
	return out
}

func (s *Service) LoadReplayCheckpoint(lessonID, lessonFP, domainFP, cfgID string) (ReplayCheckpoint, bool) {
	raw, err := s.Store().Get("replay_checkpoint", lessonID)
	if err != nil || raw == nil {
		return ReplayCheckpoint{}, false
	}
	ckpt, err := decode[ReplayCheckpoint](raw)
	if err != nil {
		return ReplayCheckpoint{}, false
	}
	if ckpt.LessonFingerprint != lessonFP || ckpt.DomainFingerprint != domainFP || ckpt.ConfigurationID != cfgID {
		return ReplayCheckpoint{}, false
	}
	if ckpt.Baseline == nil {
		ckpt.Baseline = map[string][]float64{}
	}
	if ckpt.Candidate == nil {
		ckpt.Candidate = map[string][]float64{}
	}
	if ckpt.Replay == nil {
		ckpt.Replay = map[string]any{}
	}
	return ckpt, true
}

func (s *Service) SaveReplayCheckpoint(lesson model.Lesson, lessonFP, domainFP, cfgID string, baseline, candidate map[string][]float64, replay map[string]any, missing []string, status string, report ReplayReport) {
	_ = s.Host.Save("replay_checkpoint", lesson.ID, ReplayCheckpoint{
		LessonID: lesson.ID, LessonFingerprint: lessonFP, DomainFingerprint: domainFP, ConfigurationID: cfgID,
		Baseline: baseline, Candidate: candidate, Replay: replay, Missing: missing, Status: status,
		CostUSD: report.CostUSD, Usage: report.Usage,
	})
}

func (s *Service) ReplayCaseInScope(ctx context.Context, lesson model.Lesson, c model.Case) bool {
	facts, _ := s.Host.SnapshotFactsCtx(ctx, c.SnapshotID)
	return s.Host.LessonApplies(lesson, c.ID, facts)
}

func replayFieldDiffs(d model.Domain, answers []any, truth any) []map[string]any {
	if len(answers) == 0 {
		return nil
	}
	if domainHasFields(d) {
		return learning.StructuralFieldDiffsDomain(d, answers[len(answers)-1], truth)
	}
	return learning.StructuralFieldDiffs(answers[len(answers)-1], truth)
}

func (s *Service) ReplayProgressFor(lessonID string) (model.ReplayProgress, error) {
	raw, err := s.Store().Get("replay_progress", lessonID)
	if err != nil {
		return model.ReplayProgress{}, err
	}
	if raw == nil {
		return model.ReplayProgress{}, s.Host.Refuse("Assess", "no replay progress is recorded for this lesson")
	}
	return decode[model.ReplayProgress](raw)
}

func (s *Service) ReplayAnswer(ctx context.Context, c model.Case, d model.Domain, cfg model.Configuration, candidate *model.Lesson) (any, error) {
	answer, _, err := s.ReplayAnswerUsage(ctx, c, d, cfg, candidate)
	return answer, err
}

func (s *Service) ReplayAnswerUsage(ctx context.Context, c model.Case, d model.Domain, cfg model.Configuration, candidate *model.Lesson) (any, providers.Usage, error) {
	facts, err := s.Host.SnapshotFactsCtx(ctx, c.SnapshotID)
	if err != nil {
		return nil, providers.Usage{}, err
	}
	applicable := s.Host.ApplicableLessons(ctx, cfg, c.ID, facts)
	if candidate != nil && s.Host.LessonApplies(*candidate, c.ID, facts) {
		applicable = append(applicable, *candidate)
	}
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := make([]string, 0, len(applicable))
	for _, item := range applicable {
		lessons = append(lessons, item.Statement)
	}
	images := s.Host.CaseImages(c)
	_, memorySnippets := s.Host.RetrieveDecisionMemory(ctx, c, d, facts)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "input": c.Input, "images": images,
		"tool_traces": ReadOnlyToolTraces(c.ToolTraces), "decision_memory": memorySnippets,
	}
	req := providers.Request{
		Instructions: redact.Text(cfg.Instructions), Snapshot: asMap(redact.Value(snapshotDoc)),
		Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
		AnswerFields: answerFieldDocs(d), Images: providerImages(images), DecisionMemory: memorySnippets,
	}
	var usage providers.Usage
	var lastErr error
	for attempt := 0; attempt < replayAnswerAttempts; attempt++ {
		resp, callErr := s.Host.Complete(d, req, facts, lessons)
		usage = addUsageToProvider(usage, resp.Usage)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if truncatedAnswer(resp) {
			recovered, recoverUsage, recoverErr := s.RecoverTruncatedReplay(d, req, facts, lessons, resp)
			usage = addUsageToProvider(usage, recoverUsage)
			if recoverErr != nil {
				lastErr = recoverErr
				continue
			}
			resp = recovered
		}
		if resp.Failed {
			lastErr = s.Host.Refuse("Assess", first(resp.FailureReason, "model service failed during replay"))
			continue
		}
		if resp.Parsed == nil || resp.Parsed["answer"] == nil {
			lastErr = s.Host.Refuse("Assess", "replay produced an incomplete answer")
			continue
		}
		proposed := resp.Parsed["answer"]
		answer, _ := s.ApplyLessonList(c.ID, facts, proposed, applicable)
		if domainHasFields(d) && fmt.Sprint(answer) != "cannot_answer" {
			resp.Parsed["answer"] = answer
			resp.Parsed["fields"] = withLessonValues(resp.Parsed["fields"], proposed, answer)
			_, values, parseErr := parseFieldProposals(d, resp.Parsed, stringSlice(resp.Parsed["cited_evidence"]))
			if parseErr != nil {
				lastErr = s.Host.Refuse("Assess", parseErr.Error())
				continue
			}
			return values, usage, nil
		}
		return answer, usage, nil
	}
	if lastErr == nil {
		lastErr = s.Host.Refuse("Assess", "replay produced an incomplete answer")
	}
	return nil, usage, lastErr
}

// withLessonValues carries what the lessons changed in the answer over to the
// field list. The field list is what gets scored, so without this a lesson
// that changes a field would be compared with itself.
func withLessonValues(fields, before, after any) any {
	docs := fieldDocMaps(fields)
	old, _ := asStructuredMap(before)
	now, ok := asStructuredMap(after)
	if len(docs) == 0 || !ok {
		return fields
	}
	out := make([]any, 0, len(docs))
	for _, doc := range docs {
		name := strings.TrimSpace(fmt.Sprint(doc["name"]))
		if value, exists := now[name]; exists && !answersEqual(old[name], value) {
			doc = maps.Clone(doc)
			doc["value"] = value
		}
		out = append(out, doc)
	}
	return out
}

func (s *Service) RecoverTruncatedReplay(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, resp providers.Response) (providers.Response, providers.Usage, error) {
	var extra providers.Usage
	nextTokens := providers.EscalateMaxTokens(req.MaxTokens, reasoningObserved(s.Host.ProviderFor("worker"), resp))
	if nextTokens > req.MaxTokens {
		req.MaxTokens = nextTokens
		s.Host.Event("truncation_retry", map[string]any{"purpose": "replay", "max_tokens": nextTokens, "finish_reason": resp.FinishReason})
		retried, err := s.Host.Complete(d, req, facts, lessons)
		extra = addUsageToProvider(extra, retried.Usage)
		if err != nil {
			return retried, extra, err
		}
		if !truncatedAnswer(retried) {
			return retried, extra, nil
		}
		resp = retried
	}
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + truncationRecoveryPrompt())
	req.ReasoningEffort = "none"
	req.SkipTruncationRetry = true
	s.Host.Event("truncation_recovery", map[string]any{
		"purpose": "replay", "max_tokens": req.MaxTokens, "finish_reason": resp.FinishReason,
		"reasoning_tokens": resp.Usage.ReasoningTokens, "completion_tokens": resp.Usage.CompletionTokens,
	})
	recovered, err := s.Host.Complete(d, req, facts, lessons)
	extra = addUsageToProvider(extra, recovered.Usage)
	if err != nil {
		return recovered, extra, err
	}
	if truncatedAnswer(recovered) || recovered.Parsed == nil || recovered.Parsed["answer"] == nil {
		return recovered, extra, s.Host.Refuse("Assess", "replay produced an incomplete answer")
	}
	return recovered, extra, nil
}

func (s *Service) ApplyLessonList(caseID string, facts []model.Evidence, answer any, lessons []model.Lesson) (any, []string) {
	current := answer
	live := s.Host.LiveWorker()
	abstain := fmt.Sprint(answer) == "cannot_answer" && incompleteEvidence(facts)
	ordered := SettleLessonOrder(lessons)
	applied := make([]string, 0, len(ordered))
	for _, lesson := range ordered {
		if !s.Host.LessonApplies(lesson, caseID, facts) {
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

func ReadOnlyToolTraces(traces []model.ToolTrace) []model.ToolTrace {
	out := make([]model.ToolTrace, 0, len(traces))
	for _, trace := range traces {
		if trace.IsError {
			continue
		}
		out = append(out, trace)
	}
	return out
}

func SettleLessonOrder(lessons []model.Lesson) []model.Lesson {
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

// GroundTruth is the known right answer of a case. In autonomous mode that is a
// person's decision, then a verified outcome, then what agents accepted
// themselves. In the other modes only decisions count.
func (s *Service) GroundTruth(c model.Case, opts AssessOptions) (any, bool) {
	if s.Host.ReadTheWeb(c) {
		return nil, false
	}
	if truth, _, ok := s.OutcomeTruth(c, opts); ok {
		return truth, true
	}
	if c.DecisionID != "" {
		raw, _ := s.Store().Get("decision", c.DecisionID)
		if raw != nil {
			dec, err := decode[model.Decision](raw)
			if err == nil {
				if dec.ConfirmedAnswer != nil {
					return dec.ConfirmedAnswer, true
				}
				if dec.Verdict == "accept" && c.ProposalID != "" {
					prop, err := s.Host.GetProposal(c.ProposalID)
					if err == nil {
						return prop.Answer, true
					}
				}
			}
		}
	}
	if (opts.IncludeProposed || len(opts.HeldOutCaseIDs) > 0) && c.ProposalID != "" {
		prop, err := s.Host.GetProposal(c.ProposalID)
		if err == nil {
			return prop.Answer, true
		}
	}
	return nil, false
}

func ScoreAgainstTruth(d model.Domain, answer, truth any) float64 {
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
		score, _ := learning.MixFieldScores(d, got, want)
		return score
	}
	if learning.NumericScoringEnabled(d) {
		return learning.ScoreAnswerConfigured(d, "", kind, answer, truth, d.CannotAnswerScore, d.PersonMustDecideScore, correctIsPerson)
	}
	return learning.ScoreAnswer(kind, fmt.Sprint(answer), fmt.Sprint(truth), d.CannotAnswerScore, d.PersonMustDecideScore, correctIsPerson)
}

func (s *Service) AssessmentFresh(lesson model.Lesson, d model.Domain, cfg model.Configuration) string {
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

func (s *Service) recordJudge(ctx context.Context, lesson model.Lesson, result map[string]any, cases int) {
	judge := s.Host.ProviderFor(providers.RoleJudge)
	if judge == nil {
		return
	}
	resp, err := judge.Complete(ctx, providers.Request{
		Purpose: "assess", Instructions: s.Host.WithRolePrompt(lesson.DomainID, "judge", lesson.Statement),
		Snapshot: map[string]any{"lesson_id": lesson.ID, "baseline_cases": cases, "replay": result["replay_cases"]},
	})
	body := map[string]any{"role": "judge", "provider": judge.Name(), "model": providers.ModelOf(judge)}
	if usage := usageFields(resp.Usage); usage != nil {
		for k, v := range usage {
			body[k] = v
		}
	}
	s.Host.Event("model_call", body)
	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	_ = s.Store().RecordUsage(ids.New("use"), lesson.DomainID, "judge", resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, 0, s.Clock().NowISO())
	if d, derr := s.Host.GetDomain(lesson.DomainID); derr == nil {
		_ = s.Host.SettleModelCall(d, "judge", "", d.UnitCosts["propose"], resp.Usage, err != nil)
	}
	result["judge_provider"] = judge.Name()
	result["judge_model"] = providers.ModelOf(judge)
	if err == nil && resp.Parsed != nil {
		result["judge_notes"] = resp.Parsed
	}
}
