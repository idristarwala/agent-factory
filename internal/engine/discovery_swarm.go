package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func wantsSwarm(req InvestigationRequest) bool {
	return req.Swarm || len(req.PartitionBy) > 0 || req.MaxRounds > 1
}

func (f *Factory) runSwarmInvestigation(ctx context.Context, run model.InvestigationRun, req InvestigationRequest, records []discovery.Record, snap model.DatasetSnapshot, discoveryRecs, holdoutRecs []discovery.Record) (model.InvestigationRun, error) {
	d, err := f.getDomain(run.DomainID)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	policy := normalizeSwarmDiscovery(d.SwarmPolicy)
	maxRounds := req.MaxRounds
	if maxRounds <= 0 {
		maxRounds = policy.DiscoveryRounds
	}
	if maxRounds <= 0 {
		maxRounds = 3
	}
	run.Swarm = true
	run.Seed = req.Seed
	run.PartitionBy = append([]string{}, req.PartitionBy...)
	run.PartitionKind = first(req.PartitionKind, "dimension")
	run.MaxRounds = maxRounds

	rawDiscovery := recordsToMaps(discoveryRecs)
	rawHoldout := recordsToMaps(holdoutRecs)
	if len(req.HoldoutRecords) > 0 {
		rawHoldout = req.HoldoutRecords
		run.HoldoutRecords = req.HoldoutRecords
	}
	for _, script := range req.Scripts {
		pre := PreflightStarlark(script, rawDiscovery)
		if !pre.OK {
			_, _ = f.PostInvestigationFinding(model.InvestigationFinding{
				InvestigationID: run.ID, DomainID: run.DomainID, Round: 0, AuthorID: "code-fixer", AuthorRole: "code_fixer",
				Kind: model.FindingKindExecution, ExecutionStatus: model.ExecutionError, Body: pre.Error, Hypothesis: script,
			}, false)
		}
	}
	snapHash := snapshotHashOf(append(append([]map[string]any{}, rawDiscovery...), rawHoldout...))

	guardLimit := discoveryLimitUSD(d, policy, req.MaxCostUSD)
	// Partition estimates used to be a few cents. Actual model spend is larger,
	// so an unset run cap follows the domain spending limit.
	if req.MaxCostUSD <= 0 && !d.UnlimitedSpending && d.LimitUSD() > guardLimit {
		guardLimit = d.LimitUSD()
	}
	guard := NewBudgetGuard(guardLimit)
	req.InvestigationID = run.ID
	partitions := f.ensurePartitions(run, req, rawDiscovery)
	if req.MaxCostUSD <= 0 && req.MaxTokens <= 0 {
		req.MaxTokens = discovery.DefaultRunTokens * max(1, len(partitions)) * max(1, maxRounds)
	}
	req.Budget = f.bindDiscoveryBudgetSpent(d, req, run.CostUSD, run.TokensUsed)
	if req.Temperature != nil || req.ModelSeed != 0 {
		modelID := ""
		if p := f.workerProvider(); p != nil {
			modelID = providers.ModelOf(p)
		}
		if !providers.SamplingSupported(modelID, req.Temperature != nil, req.ModelSeed != 0) {
			run.Warning = strings.TrimSpace(run.Warning + " sampling was not fixed for this model")
		}
	}

	completedRounds, _ := f.Store.ListRounds(run.ID)
	startRound := len(completedRounds) + 1
	if startRound < 1 {
		startRound = 1
	}

	lastMetric, stall, followSlice := resumeSwarmState(completedRounds)
	stopReason := "max_rounds"
	allFindings := []detectedPattern{}
	team := f.newSwarmTeam(d, &run, req, rawDiscovery, snapHash)
	searchUntil := team.searchDeadline(ctx)

	rounds := &swarmRounds{}
	defer rounds.end()
	for round := startRound; round <= maxRounds; round++ {
		if cancelled, current := f.investigationCancelled(run.ID); cancelled {
			return current, nil
		}
		if interrupted(ctx) {
			return run, ctx.Err()
		}
		if ctx.Err() != nil {
			stopReason = "max_wall_time"
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			break
		}
		if stopped, reason := guard.Stopped(); stopped {
			stopReason = reason
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			break
		}
		if req.Budget != nil {
			if stopped, reason := req.Budget.Stopped(); stopped {
				stopReason = reason
				run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
				run.Error = "investigation exceeded discovery budget"
				break
			}
		}

		ctx := rounds.start(ctx, round, len(partitions))
		searchCtx, endSearch := context.WithDeadline(ctx, searchUntil)
		defer endSearch()
		run.CurrentRound = round
		_ = f.save("investigation_run", run.ID, run)

		share := round > 1 || policy.ShareFindings
		board := f.findingContext(run.ID, "coordinator", round, policy.FindingContextLimit, share)
		if team.reviewing {
			req.Budget.HoldBack(team.reviewers.HoldBackShare(req.Budget, req.MaxPromptTokens))
		}

		partitions = f.preparePartitionsForRound(partitions, round)
		ranked := rankPartitions(partitions, round)
		roundFindings := []detectedPattern{}
		for _, item := range ranked {
			part := partitionByKey(partitions, item.Key)
			if partitionFinishedInRound(part, round) {
				// This round was interrupted after it finished this partition.
				for _, rec := range part.Findings {
					if hit, ok := patternFromRecord(rec); ok {
						roundFindings = append(roundFindings, hit)
					}
				}
				continue
			}
			if searchCtx.Err() != nil && ctx.Err() == nil {
				// Only the time kept for the debate is left.
				rounds.skipped++
				run.SkippedPartitions = appendUnique(run.SkippedPartitions, part.PartitionKey)
				continue
			}
			if !guard.Reserve(item.EstimatedCost) {
				rounds.skipped++
				run.SkippedPartitions = appendUnique(run.SkippedPartitions, part.PartitionKey)
				continue
			}
			claimed, held, claimErr := f.Store.ClaimPartition(run.ID, part.PartitionKey, "worker-"+run.ID, ids.New("fnc"), time.Duration(policy.PartitionLeaseTTLSec)*time.Second, time.Now().UTC())
			if claimErr != nil || !held {
				guard.Release(item.EstimatedCost)
				if part.Status != "completed" {
					run.FailedPartitions = appendUnique(run.FailedPartitions, part.PartitionKey)
				}
				continue
			}
			subset := filterPartitionRecords(rawDiscovery, part)
			if len(followSlice) > 0 {
				subset = filterSlice(subset, followSlice)
			}
			rounds.ran++
			before := 0.0
			if req.Budget != nil {
				before = req.Budget.SpentCost()
			}
			scope := searchScope(part.PartitionKey, followSlice)
			req.Team = team.share(board, scope, round)
			plan, found, execErr := f.runPartitionSearch(searchCtx, run, d, round, claimed, subset, snapHash, req)
			standing := team.observe(part.PartitionKey, scope, round, plan, found, subset)
			team.store(&run)
			actual := 0.0
			if req.Budget != nil {
				actual = req.Budget.SpentCost() - before
				if actual < 0 {
					actual = 0
				}
			}
			guard.Commit(item.EstimatedCost, actual)
			run.HypothesesTested += plan.HypothesesTested
			if req.Budget != nil {
				run.CostUSD = req.Budget.SpentCost()
				run.TokensUsed = req.Budget.SpentTokens()
				// Saving over a cancel request would lose it.
				if cancelled, _ := f.investigationCancelled(run.ID); !cancelled {
					_ = f.save("investigation_run", run.ID, run)
				}
			}
			if execErr != nil && interrupted(ctx) {
				break
			}
			claimed.Findings = patternsToMaps(found)
			claimed.UpdatedAt = f.Clock.NowISO()
			claimed.Round = round
			if execErr != nil {
				rounds.failed++
				claimed.Status = "failed"
				claimed.Error = execErr.Error()
				run.FailedPartitions = appendUnique(run.FailedPartitions, claimed.PartitionKey)
				_, _ = f.PostInvestigationFinding(model.InvestigationFinding{
					InvestigationID: run.ID, DomainID: run.DomainID, Round: round, AuthorID: claimed.PartitionKey,
					AuthorRole: "partition", Kind: model.FindingKindExecution, ExecutionStatus: model.ExecutionError,
					Body: execErr.Error(),
				}, false)
			} else {
				claimed.Status = "completed"
				claimed.EverCompleted = true
				roundFindings = append(roundFindings, found...)
				allFindings = append(allFindings, found...)
				// A settled finding that an agent came back to still counts for how the
				// round went. It is not tested again.
				roundFindings = append(roundFindings, standing...)
			}
			if err := f.Store.CompletePartition(claimed, claimed.FencingToken); err != nil {
				run.FailedPartitions = appendUnique(run.FailedPartitions, claimed.PartitionKey)
			}
			partitions = replacePartition(partitions, claimed)
		}

		if interrupted(ctx) {
			// The round is not recorded, so it continues from its open partitions.
			return f.leaveInterrupted(ctx, run)
		}
		// The search may have used up its share. What was held back is for the debate.
		searchOver := req.Budget.ReleaseHoldBack()
		merged := mergePatterns(roundFindings, rawDiscovery)
		metric := bestEffect(merged)
		objectiveOK, flag := objectiveCheck(policy, metric, lastMetric)
		if flag != "" {
			run.ObjectiveFlags = appendUnique(run.ObjectiveFlags, flag)
		}

		if round > 1 {
			if metric > lastMetric+1e-9 {
				stall = 0
			} else {
				stall++
			}
		}
		criticWoke, criticReason := false, ""
		if criticEnabled(policy) {
			switch {
			case nearDuplicateStall(f, run, policy):
				criticWoke, criticReason = true, "near_duplicate_hypotheses"
			case stall >= policy.CriticStallRounds:
				criticWoke, criticReason = true, "stall"
			}
		}
		if criticWoke {
			run.CriticWakes++
		}
		spent := req.Budget.SpentCost()
		team.debate(ctx, &run, round, criticReason)
		guard.Commit(0, req.Budget.SpentCost()-spent)
		if interrupted(ctx) {
			// What the debate settled is saved. The round goes on from there.
			return f.leaveInterrupted(ctx, run)
		}
		// Without a ruling a stalled search widens. That is the coordinator's rule and
		// not a verdict, so the round records none.
		widen := team.direction == discovery.DirectionWiden || criticWoke && team.direction == ""
		if widen {
			followSlice = map[string]any{}
		}
		if criticWoke && !team.reviewing {
			_, _ = f.PostInvestigationFinding(model.InvestigationFinding{
				InvestigationID: run.ID, DomainID: run.DomainID, Round: round, AuthorID: "coordinator", AuthorRole: "coordinator",
				Kind: model.FindingKindChallenge, ExecutionStatus: model.ExecutionOK,
				Body: "the search stopped improving (" + criticReason + "), so the next round searches all of the data", Hypothesis: criticReason,
			}, false)
		}
		lead := bestPattern(team.leads(merged))

		followUps := []map[string]any{}
		if lead.Mechanism != "" && round < maxRounds && !widen {
			narrowed := narrowSlice(lead, rawDiscovery)
			if len(narrowed) > len(lead.Slice) {
				followUps = append(followUps, map[string]any{
					"reason": "promising lead needs a narrower slice", "from": lead.Slice, "to": narrowed, "mechanism": lead.Mechanism,
				})
				followSlice = narrowed
			} else if next := narrowBySliceKeys(lead, rawDiscovery, d.PatternVocab.SliceKeys); len(next) > len(lead.Slice) {
				followUps = append(followUps, map[string]any{
					"reason": "promising lead needs a narrower pack slice", "from": lead.Slice, "to": next, "mechanism": lead.Mechanism,
				})
				followSlice = next
			}
		}

		roundRec := model.InvestigationRound{
			ID: ids.New("rnd"), InvestigationID: run.ID, Round: round, FollowUps: followUps,
			Metric: metric, ObjectiveOK: objectiveOK,
			CriticWoke: criticWoke, CriticReason: criticReason, ArbiterVerdict: team.direction, CreatedAt: f.Clock.NowISO(),
		}

		run.HypothesisCount, _ = f.Store.CountTriedHypotheses(run.DomainID, run.ID)
		if req.Budget != nil {
			run.CostUSD = req.Budget.SpentCost()
			run.TokensUsed = req.Budget.SpentTokens()
		} else {
			run.CostUSD = guard.Spent()
		}

		criticPending := criticEnabled(policy) && stall < policy.CriticStallRounds && round < maxRounds
		if round > 1 && len(followUps) == 0 && !criticWoke && !criticPending && stall >= policy.CriticStallRounds {
			stopReason = "converged"
			roundRec.StopReason = stopReason
			_ = f.Store.PutRound(roundRec)
			rounds.note(roundRec, len(merged))
			break
		}
		if round == maxRounds {
			stopReason = "max_rounds"
			roundRec.StopReason = stopReason
		}
		_ = f.Store.PutRound(roundRec)
		rounds.note(roundRec, len(merged))
		lastMetric = metric
		if searchCtx.Err() != nil {
			stopReason = "max_wall_time"
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			run.Error = "investigation exceeded time budget"
			break
		}
		if searchOver != "" {
			stopReason = searchOver
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			run.Error = "investigation exceeded discovery budget"
			break
		}
		if stopped, reason := guard.Stopped(); stopped {
			stopReason = reason
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			break
		}
		if req.Budget != nil {
			if stopped, reason := req.Budget.Stopped(); stopped {
				stopReason = reason
				run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
				run.Error = "investigation exceeded discovery budget"
				break
			}
		}
	}

	rounds.end()
	if ctx.Err() != nil && !interrupted(ctx) {
		stopReason = "max_wall_time"
		run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
		if strings.TrimSpace(run.Error) == "" {
			run.Error = "investigation exceeded time budget"
		}
	}

	// A restart or an error can leave findings without a ruling.
	if ctx.Err() == nil {
		team.debate(ctx, &run, run.CurrentRound, "")
	}
	if interrupted(ctx) {
		return f.leaveInterrupted(ctx, run)
	}
	candidates, held := team.promoted(mergePatterns(append(allFindings, f.restoreSwarmFindings(run.ID)...), rawDiscovery))
	verdicts := f.confirmOnHoldout(ctx, d, run, snapHash, candidates, rawDiscovery, rawHoldout, snap, req)
	team.settle(&run, verdicts, candidates)
	verdicts = append(verdicts, held...)
	confirmed := confirmedSwarmPatterns(verdicts)
	run.ConfirmedPatterns = confirmed
	run.Patterns = confirmed
	run.HypothesisCount, _ = f.Store.CountTriedHypotheses(run.DomainID, run.ID)
	if req.Budget != nil {
		run.CostUSD = req.Budget.SpentCost()
		run.TokensUsed = req.Budget.SpentTokens()
	} else {
		run.CostUSD = guard.Spent()
	}
	if n := len(confirmed); n > 0 {
		run.CostPerFinding = run.CostUSD / float64(n)
	}
	run.NoPattern = len(confirmed) == 0

	run.StopReason = stopReason
	// The holdout is read once, after the last round, so memory gets one verdict
	// per candidate.
	f.rememberConfirmedDiscovery(d, req, verdicts)
	if run.Status != model.InvestigationBudget && run.Status != model.InvestigationCancelled {
		if swarmDiscoveryFailed(partitions, run) {
			run.Status, run.State = model.InvestigationFailed, model.InvestigationFailed
			run.NoPattern = false
			run.StopReason = "execution_error"
			if strings.TrimSpace(run.Error) == "" {
				run.Error = "discovery execution failed"
			}
		} else {
			run.Status, run.State = model.InvestigationCompleted, model.InvestigationCompleted
		}
	}
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	if run.Status == model.InvestigationCompleted {
		gated, gateErr := f.finishInvestigationDone(run)
		if gateErr != nil {
			return run, gateErr
		}
		run = gated
	}
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	f.event("investigation_completed", map[string]any{
		"id": run.ID, "domain_id": run.DomainID, "patterns": len(run.ConfirmedPatterns),
		"no_pattern": run.NoPattern, "stop_reason": run.StopReason, "cost_usd": run.CostUSD,
		"hypothesis_count": run.HypothesisCount, "status": run.Status, "error": run.Error,
	})
	return run, nil
}

// leaveInterrupted ends a run that was cancelled, or parks it for the next start.
func (f *Factory) leaveInterrupted(ctx context.Context, run model.InvestigationRun) (model.InvestigationRun, error) {
	if cancelled, current := f.investigationCancelled(run.ID); cancelled {
		return current, nil
	}
	return run, ctx.Err()
}

func swarmDiscoveryFailed(partitions []model.InvestigationPartition, run model.InvestigationRun) bool {
	if len(run.ConfirmedPatterns) > 0 {
		return false
	}
	completed, failed := 0, 0
	for _, part := range partitions {
		if part.Status == "completed" || part.EverCompleted {
			completed++
			continue
		}
		if part.Status == "failed" {
			failed++
		}
	}
	if failed == 0 {
		failed = len(run.FailedPartitions)
	}
	return failed > 0 && completed == 0
}

func (f *Factory) runPartitionSearch(ctx context.Context, run model.InvestigationRun, d model.Domain, round int, part model.InvestigationPartition, records []map[string]any, snapHash string, req InvestigationRequest) (plan DiscoveryQueryPlan, found []detectedPattern, err error) {
	ctx, span := obs.Start(ctx, "discovery.partition", obs.WithAttrs("agent_factory.partition", part.PartitionKey, "agent_factory.partition.records", len(records)))
	defer func() {
		span.Set("agent_factory.findings.count", len(found))
		endStep(span, err)
	}()
	return f.searchPartition(ctx, run, d, round, part, records, snapHash, req)
}

func (f *Factory) searchPartition(ctx context.Context, run model.InvestigationRun, d model.Domain, round int, part model.InvestigationPartition, records []map[string]any, snapHash string, req InvestigationRequest) (DiscoveryQueryPlan, []detectedPattern, error) {
	records = filterPartitionRecords(records, part)
	plan, found, err := f.RunDiscoverySpecialist(ctx, d, req, records, part.PartitionKey)
	if err != nil {
		return plan, nil, err
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Effect == found[j].Effect {
			return found[i].Mechanism < found[j].Mechanism
		}
		return found[i].Effect > found[j].Effect
	})
	for _, hit := range found {
		statement := hit.Mechanism + " " + fmt.Sprint(hit.Slice)
		rec, _, err := f.RegisterHypothesis(run.DomainID, run.ID, snapHash, hit.Slice, hit.Mechanism, swarmHypothesisMeasure(req, hit), statement, part.PartitionKey, round, false)
		if err != nil {
			return plan, found, err
		}
		if rec.Status != model.HypothesisDuplicate {
			_ = f.markHypothesis(rec, model.HypothesisTesting, hit.PValue, 0, nil)
		}
		_, _ = f.PostInvestigationFinding(model.InvestigationFinding{
			InvestigationID: run.ID, DomainID: run.DomainID, Round: round, AuthorID: part.PartitionKey, AuthorRole: "specialist",
			Kind: model.FindingKindFinding, Hypothesis: statement, Slice: hit.Slice, Mechanism: hit.Mechanism,
			Statistics: map[string]any{"p_value": hit.PValue, "effect_size": hit.Effect, "support": hit.Support, "query_kind": hit.QueryKind, "query": hit.Query, "path": hit.Path, "source": discoveryFindingSource(hit.Path), "measure": swarmHypothesisMeasure(req, hit), "event_over": hit.EventOver, "pattern": patternRecord(hit)},
			Confidence: 1 - hit.PValue, ExecutionStatus: model.ExecutionOK, Body: statement,
		}, false)
	}
	return plan, found, nil
}

func (f *Factory) confirmSwarmPatterns(ctx context.Context, d model.Domain, run model.InvestigationRun, snapHash string, candidates []detectedPattern, discovery, holdout []map[string]any, snap model.DatasetSnapshot, req InvestigationRequest) []map[string]any {
	return confirmedSwarmPatterns(f.confirmSwarmPatternVerdicts(ctx, d, run, snapHash, candidates, discovery, holdout, snap, req))
}

func confirmedSwarmPatterns(verdicts []map[string]any) []map[string]any {
	var confirmed []map[string]any
	for _, item := range verdicts {
		if item["confirmed"] == true {
			confirmed = append(confirmed, item)
		}
	}
	return confirmed
}

// confirmSwarmPatternVerdicts scores every candidate. Confirmed patterns,
// holdout or harm rejections, and inconclusive checks stay distinct so memory
// does not treat an undecided lead as a failed finding.
func (f *Factory) confirmSwarmPatternVerdicts(ctx context.Context, d model.Domain, run model.InvestigationRun, snapHash string, candidates []detectedPattern, discovery, holdout []map[string]any, snap model.DatasetSnapshot, req InvestigationRequest) []map[string]any {
	if snap.Truncated {
		out := make([]map[string]any, 0, len(candidates))
		for _, cand := range candidates {
			out = append(out, map[string]any{
				"slice": cand.Slice, "mechanism": cand.Mechanism, "measure": cand.Measure,
				"validation_status": "inconclusive", "confirmed": false,
				"reason": "truncated data cannot confirm a pattern",
			})
		}
		return out
	}
	family, _ := f.Store.CountTriedHypotheses(run.DomainID, run.ID)
	// Every comparison of every round and partition counts, not only the ideas that
	// were written down.
	family = max(max(family, run.HypothesesTested), len(candidates))
	raws := make([]float64, 0, len(candidates))
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	for i := range candidates {
		if err := loop.MeasureFinding(context.WithoutCancel(ctx), &candidates[i], d, discoveryRequest(req), discovery); err != nil {
			candidates[i].PValue = 1
		}
		cand := candidates[i]
		raws = append(raws, patternRawP(cand))
	}
	method := f.discoveryPolicy(d).Correction
	if method == "" || method == learning.DefaultCorrection {
		method = "benjamini_yekutieli"
	}
	adjusted := learning.AdjustPValuesInFamily(raws, method, family)
	ebh := learning.EBHFromP(raws, f.discoveryPolicy(d).Alpha)
	alpha := f.discoveryPolicy(d).Alpha
	var verdicts []map[string]any
	holdoutCache := map[string][]detectedPattern{}
	for i, cand := range candidates {
		keys := append([]string{}, cand.SliceKeys...)
		if len(keys) == 0 {
			keys = append(keys, d.PatternVocab.SliceKeys...)
		}
		if len(keys) == 0 {
			for key := range cand.Slice {
				keys = append(keys, key)
			}
		}
		plan := candidateQueryPlan(cand, keys)
		cacheKey := plan.Kind + "|" + discoveryPlanQuery(plan) + "|" + fmt.Sprint(plan.SliceKeys) + "|" + plan.Measure + "|" + plan.SQLSchema.Identity()
		holdFound, cached := holdoutCache[cacheKey]
		if !cached && planHasQuery(plan) {
			var holdErr error
			holdFound, holdErr = f.executeDiscoveryPlan(obs.WithoutContent(context.WithoutCancel(ctx)), plan, d, InvestigationRequest{Measures: []string{cand.Measure}, GroupBy: keys, PartitionBy: keys}, holdout)
			if holdErr != nil {
				holdFound = nil
			}
			holdoutCache[cacheKey] = holdFound
		}
		holdOK := false
		holdCand := cand
		if !holdCand.LevelShift {
			holdCand.Effect = meanDifferenceEffect(holdCand, discovery)
		}
		fillShiftLevels(&holdCand, discovery, holdCand.Measure)
		holdSupport := 0
		if cand.Basis != nil {
			ok, measured, holdErr := f.replicateDiscoveryHoldout(context.WithoutCancel(ctx), plan, holdCand, holdout, d, InvestigationRequest{})
			holdOK, holdSupport = ok && holdErr == nil, measured.Support
		} else if planHasQuery(plan) {
			holdOK = holdoutSupportsQuery(holdCand, holdFound, holdout)
		} else {
			holdOK = holdoutSupportsSlice(holdCand, holdout)
		}
		for _, rec := range holdout {
			match := cand.Basis == nil
			if !sliceMatches(cand.Slice, rec) {
				match = false
			}
			if match {
				holdSupport++
			}
		}
		harmBroken := 0
		if !holdOK {
			harmBroken = 1
		}
		harm := learning.EvaluateHarm(holdSupport, harmBroken, max(holdSupport+harmBroken, 1), adjusted[i], float64(harmBroken), 0, nil, f.harmPolicy(d, model.LessonJudgment))
		matchOK := cand.Support >= 2 && cand.Effect != 0 && holdSupport >= 2
		status := model.HypothesisInconclusive
		verdict := "inconclusive"
		reason := "trust checks did not confirm the pattern"
		switch {
		case !holdOK:
			status = model.HypothesisRejected
			verdict = "failed"
			reason = "holdout did not support the discovery slice"
		case !harm.Pass:
			status = model.HypothesisRejected
			verdict = harm.Verdict
			reason = harm.Reason
		case adjusted[i] > alpha || !ebh[i]:
			status = model.HypothesisInconclusive
			reason = "adjusted significance does not survive both e-BH and " + method + " control"
		case !discoveryEffectPasses(cand, discovery, cand.Measure):
			status = model.HypothesisInconclusive
			reason = "effect size is below the practical floor"
		case !matchOK:
			reason = "matched comparison did not isolate a slice-specific effect"
		default:
			status = model.HypothesisSupported
			verdict = "confirmed"
			reason = "FDR, holdout, harm tolerance, and matched comparison all passed"
			if cand.EventOver {
				reason = eventOverReason
			}
		}
		fp := HypothesisFingerprint(cand.Slice, cand.Mechanism, swarmHypothesisMeasure(req, cand), snapHash)
		if row, err := f.Store.GetHypothesisByFingerprint(run.DomainID, snapHash, fp); err == nil && row != nil {
			_ = f.markHypothesis(*row, status, cand.PValue, adjusted[i], nil)
		}
		queryKind, query := cand.EvidenceQuery()
		item := map[string]any{
			"slice": cand.Slice, "mechanism": cand.Mechanism, "measure": cand.Measure, "onset": cand.Onset, "support": cand.Support,
			"effect_size": cand.Effect, "p_value": cand.PValue, "adjusted_p": adjusted[i], "hypothesis_count": family,
			"validation_status": verdict, "confirmed": verdict == "confirmed", "reason": reason,
			"holdout": holdOK, "harm_pass": harm.Pass, "path": cand.Path, "source": discoveryFindingSource(cand.Path), "e_value": learning.PToE(cand.PValue),
			"correction": method, "event_over": cand.EventOver, "query": query, "query_kind": queryKind, "statement": cand.Statement,
			"checks": append(append([]findingCheck{}, cand.Checks...), findingCheck{Name: "holdout", Passed: holdOK}),
		}
		if verdict == "confirmed" {
			subject := cand.Mechanism + "|" + fmt.Sprint(cand.Slice)
			f.rememberReplicationHoldout(run.DomainID, subject, replicationEvidence{Slice: cand.Slice, Mechanism: cand.Mechanism, Holdout: holdout, Vocab: d.PatternVocab, SliceKeys: keys, Query: cand.Query, QueryKind: cand.QueryKind, Measure: cand.Measure, Effect: holdCand.Effect, LevelShift: cand.LevelShift || holdCand.BeforeLevel != holdCand.AfterLevel, EventOver: cand.EventOver, SQLSchema: cand.SQLSchema, BeforeLevel: holdCand.BeforeLevel, AfterLevel: holdCand.AfterLevel, Finding: computedFinding(holdCand)})
			gate, gateErr := f.RunReplicationGate(run.DomainID, "pattern", subject, 1, true)
			item["replication"] = gate
			if gateErr != nil || !gate.Passed {
				verdict = "failed"
				reason = replicationRefuseReason(gate)
				item["validation_status"] = verdict
				item["confirmed"] = false
				item["reason"] = reason
			} else {
				pattern := PatternValidation{
					ID: ids.New("pat"), DomainID: run.DomainID, Statement: cand.Mechanism + " " + fmt.Sprint(cand.Slice),
					Slice: sliceText(cand.Slice), Verdict: "supports", Reason: reason,
					Holdout: map[string]any{"supported": holdOK, "investigation_id": run.ID},
					RawP:    cand.PValue, AdjustedP: adjusted[i], Correction: method,
					HypothesisCount: family, DiscoveryRunID: run.ID, CreatedAt: f.Clock.NowISO(),
					Replication: &gate, EventOver: cand.EventOver,
				}
				_ = f.save("pattern", pattern.ID, pattern)
				item["id"] = pattern.ID
				item["pattern_id"] = pattern.ID
				_ = f.ensurePatternMonitor(f.patternReviewFromValidation(pattern), "")
			}
		}
		verdicts = append(verdicts, item)
	}
	return verdicts
}

func (f *Factory) ensurePartitions(run model.InvestigationRun, req InvestigationRequest, records []map[string]any) []model.InvestigationPartition {
	existing, _ := f.Store.ListPartitions(run.ID)
	if len(existing) > 0 {
		return existing
	}
	parts := partitionRecords(records, req.PartitionBy, req.PartitionKind, req.Seed)
	now := f.Clock.NowISO()
	for i := range parts {
		parts[i].ID = ids.New("prt")
		parts[i].InvestigationID = run.ID
		parts[i].Status = "pending"
		parts[i].CreatedAt = now
		parts[i].UpdatedAt = now
		_ = f.Store.PutPartition(parts[i])
	}
	return parts
}

func partitionRecords(records []map[string]any, by []string, kind string, seed int64) []model.InvestigationPartition {
	if len(records) == 0 {
		return []model.InvestigationPartition{{PartitionKey: "all", Kind: "all", RecordIDs: nil, EstimatedCost: 0.01, ExpectedValue: 0.1}}
	}
	groups := map[string][]string{}
	switch {
	case kind == "hash" || (len(by) == 1 && by[0] == "hash"):
		n := 4
		for _, rec := range records {
			id := asString(rec["id"])
			h := fnv.New32a()
			_, _ = h.Write([]byte(fmt.Sprintf("%d:%s", seed, id)))
			key := fmt.Sprintf("hash-%d", int(h.Sum32())%n)
			groups[key] = append(groups[key], id)
		}
	case kind == "time" && len(by) > 0:
		field := by[0]
		for _, rec := range records {
			ts := parseTS(rec[field])
			key := "time-unknown"
			if !ts.IsZero() {
				key = "time-" + ts.UTC().Format("2006-01-02")
			}
			groups[key] = append(groups[key], asString(rec["id"]))
		}
	case len(by) > 0:
		for _, rec := range records {
			parts := make([]string, 0, len(by))
			for _, field := range by {
				parts = append(parts, field+"="+asString(rec[field]))
			}
			key := strings.Join(parts, "|")
			if key == "" {
				key = "all"
			}
			groups[key] = append(groups[key], asString(rec["id"]))
		}
	default:
		ids := make([]string, 0, len(records))
		for _, rec := range records {
			ids = append(ids, asString(rec["id"]))
		}
		groups["all"] = ids
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]model.InvestigationPartition, 0, len(keys))
	for _, key := range keys {
		ids := groups[key]
		cost := 0.01 + float64(len(ids))*0.0001
		value := 0.2 + float64(len(ids))*0.001
		out = append(out, model.InvestigationPartition{
			PartitionKey: key, Kind: first(kind, "dimension"), RecordIDs: ids,
			EstimatedCost: cost, ExpectedValue: value,
		})
	}
	return out
}

func rankPartitions(parts []model.InvestigationPartition, round int) []scheduledWork {
	items := make([]scheduledWork, 0, len(parts))
	for _, p := range parts {
		if partitionFinishedInRound(p, round) {
			continue
		}
		items = append(items, scheduledWork{Key: p.PartitionKey, ExpectedValue: p.ExpectedValue, EstimatedCost: p.EstimatedCost})
	}
	return rankByValuePerCost(items)
}

func partitionFinishedInRound(part model.InvestigationPartition, round int) bool {
	if part.Status != "completed" {
		return false
	}
	if part.Round == 0 {
		return round == 1
	}
	return part.Round == round
}

func (f *Factory) preparePartitionsForRound(parts []model.InvestigationPartition, round int) []model.InvestigationPartition {
	for i, part := range parts {
		if partitionFinishedInRound(part, round) {
			continue
		}
		if part.Status != "completed" && part.Status != "failed" {
			continue
		}
		if part.Status == "completed" {
			part.EverCompleted = true
		}
		part.Status = "pending"
		part.Holder = ""
		part.FencingToken = ""
		part.LeaseUntil = ""
		part.Error = ""
		part.UpdatedAt = f.Clock.NowISO()
		_ = f.Store.PutPartition(part)
		parts[i] = part
	}
	return parts
}

func familyPValues(raws []float64, family int) []float64 {
	m := family
	if m < len(raws) {
		m = len(raws)
	}
	out := make([]float64, m)
	copy(out, raws)
	for i := len(raws); i < m; i++ {
		out[i] = 1
	}
	return out
}

func swarmHypothesisMeasure(req InvestigationRequest, hit detectedPattern) string {
	return first(hit.Measure, first(reqMeasure(req), "value"))
}

func (f *Factory) restoreSwarmFindings(investigationID string) []detectedPattern {
	rows, err := f.ListInvestigationFindings(investigationID)
	if err != nil {
		return nil
	}
	var out []detectedPattern
	for _, row := range rows {
		if row.Kind != model.FindingKindFinding || row.ExecutionStatus != model.ExecutionOK {
			continue
		}
		if hit, ok := patternFromRecord(row.Statistics["pattern"]); ok {
			out = append(out, hit)
			continue
		}
		if parts, partErr := f.Store.ListPartitions(investigationID); partErr == nil {
			restored := false
			for _, part := range parts {
				for _, rec := range part.Findings {
					hit, ok := patternFromRecord(rec)
					if !ok || hit.Mechanism != row.Mechanism || fmt.Sprint(canonicalSlice(hit.Slice)) != fmt.Sprint(canonicalSlice(row.Slice)) {
						continue
					}
					out = append(out, hit)
					restored = true
					break
				}
				if restored {
					break
				}
			}
			if restored {
				continue
			}
		}
		hit := detectedPattern{
			Mechanism: row.Mechanism, Slice: row.Slice, Path: asString(row.Statistics["path"]),
			Query: asString(row.Statistics["query"]), QueryKind: asString(row.Statistics["query_kind"]),
			Measure: asString(row.Statistics["measure"]),
		}
		hit.PValue = asFloat(row.Statistics["p_value"])
		hit.Effect = asFloat(row.Statistics["effect_size"])
		hit.Support = int(asFloat(row.Statistics["support"]))
		if hit.Measure == "" || hit.Measure == "<nil>" {
			hit.Measure = ""
		}
		if row.Statistics["event_over"] == true {
			hit.EventOver = true
		}
		out = append(out, hit)
	}
	return out
}

func patternRecord(hit detectedPattern) map[string]any {
	raw, err := json.Marshal(hit)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func patternFromRecord(v any) (detectedPattern, bool) {
	if v == nil {
		return detectedPattern{}, false
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return detectedPattern{}, false
	}
	var hit detectedPattern
	if err := json.Unmarshal(raw, &hit); err != nil || hit.Mechanism == "" {
		return detectedPattern{}, false
	}
	return hit, true
}

func resumeSwarmState(rounds []model.InvestigationRound) (float64, int, map[string]any) {
	followSlice := map[string]any{}
	if len(rounds) == 0 {
		return 0, 0, followSlice
	}
	last := rounds[len(rounds)-1]
	if len(last.FollowUps) > 0 {
		if next, ok := last.FollowUps[0]["to"].(map[string]any); ok {
			followSlice = copyMap(next)
		}
	}
	stall := 0
	for i := 1; i < len(rounds); i++ {
		if rounds[i].Metric > rounds[i-1].Metric+1e-9 {
			stall = 0
		} else {
			stall++
		}
	}
	return last.Metric, stall, followSlice
}

func recordsToMaps(recs []discovery.Record) []map[string]any {
	out := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		row := map[string]any{}
		for k, v := range rec.Fields {
			row[k] = v
		}
		if asString(row["id"]) == "" {
			row["id"] = rec.ID
		}
		out = append(out, row)
	}
	return out
}

func filterPartitionRecords(records []map[string]any, part model.InvestigationPartition) []map[string]any {
	if len(part.RecordIDs) == 0 {
		return records
	}
	want := map[string]bool{}
	for _, id := range part.RecordIDs {
		want[id] = true
	}
	var out []map[string]any
	for _, rec := range records {
		if want[asString(rec["id"])] {
			out = append(out, rec)
		}
	}
	return out
}

func filterSlice(records []map[string]any, slice map[string]any) []map[string]any {
	if len(slice) == 0 {
		return records
	}
	var out []map[string]any
	for _, rec := range records {
		ok := true
		for k, v := range slice {
			if asString(rec[k]) != "" && asString(rec[k]) != asString(v) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, rec)
		}
	}
	if len(out) == 0 {
		return records
	}
	return out
}

func detectGeneric(records []map[string]any, req InvestigationRequest) []detectedPattern {
	recs := recordsFromAny(records)
	measure := reqMeasure(req)
	compared, err := discovery.Compare(recs, discovery.Options{GroupBy: req.GroupBy, Measure: measure, MinSupport: 2})
	if err != nil {
		return nil
	}
	var out []detectedPattern
	for _, cand := range compared.Candidates {
		slice := map[string]any{}
		for k, v := range cand.Slice.Dimensions {
			slice[k] = v
		}
		out = append(out, detectedPattern{
			Mechanism: first(cand.Mechanism, "slice_difference"), Slice: slice,
			Support: cand.Support, PValue: cand.PValue, Effect: cand.EffectSize,
		})
	}
	_ = req
	return out
}

func narrowBySliceKeys(hit detectedPattern, records []map[string]any, keys []string) map[string]any {
	next := copyMap(hit.Slice)
	if len(keys) == 0 {
		keys = inferCategoricalKeys(records)
	}
	for _, key := range keys {
		if asString(next[key]) != "" {
			continue
		}
		counts := map[string]int{}
		for _, rec := range records {
			if !sliceMatches(hit.Slice, rec) {
				continue
			}
			if v := asString(rec[key]); v != "" {
				counts[v]++
			}
		}
		best, n := "", 0
		for value, c := range counts {
			if c > n || (c == n && value < best) {
				best, n = value, c
			}
		}
		if best != "" {
			next[key] = best
			return next
		}
	}
	return next
}

func narrowSlice(hit detectedPattern, records []map[string]any) map[string]any {
	return narrowBySliceKeys(hit, records, nil)
}

func mergePatterns(found []detectedPattern, all []map[string]any) []detectedPattern {
	_ = all
	seen := map[string]bool{}
	var out []detectedPattern
	for _, hit := range found {
		key := hit.Mechanism + fmt.Sprint(canonicalSlice(hit.Slice))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, hit)
	}
	return out
}

func bestEffect(found []detectedPattern) float64 {
	best := 0.0
	for _, hit := range found {
		if abs(hit.Effect) > best {
			best = abs(hit.Effect)
		}
	}
	return best
}

func bestPattern(found []detectedPattern) detectedPattern {
	best := detectedPattern{}
	for _, hit := range found {
		if abs(hit.Effect) > abs(best.Effect) {
			best = hit
		}
	}
	return best
}

func objectiveCheck(policy model.SwarmPolicy, metric, last float64) (bool, string) {
	if policy.BusinessObjective != "" && metric == 0 && last > 0 {
		return false, "optimized metric diverged from the declared business objective"
	}
	return true, ""
}

func nearDuplicateStall(f *Factory, run model.InvestigationRun, policy model.SwarmPolicy) bool {
	rows, err := f.Store.ListHypotheses(run.DomainID, run.ID)
	if err != nil || len(rows) < 2 {
		return false
	}
	dups := 0
	for _, row := range rows {
		if row.Status == model.HypothesisDuplicate || row.Similarity >= policy.CriticSimilarity {
			dups++
		}
	}
	return dups >= 2
}

func patternsToMaps(found []detectedPattern) []map[string]any {
	out := make([]map[string]any, 0, len(found))
	for _, hit := range found {
		if rec := patternRecord(hit); rec != nil {
			out = append(out, rec)
			continue
		}
		out = append(out, map[string]any{"mechanism": hit.Mechanism, "slice": hit.Slice, "effect": hit.Effect})
	}
	return out
}

func partitionByKey(parts []model.InvestigationPartition, key string) model.InvestigationPartition {
	for _, p := range parts {
		if p.PartitionKey == key {
			return p
		}
	}
	return model.InvestigationPartition{PartitionKey: key}
}

func replacePartition(parts []model.InvestigationPartition, next model.InvestigationPartition) []model.InvestigationPartition {
	for i, p := range parts {
		if p.PartitionKey == next.PartitionKey {
			parts[i] = next
			return parts
		}
	}
	return append(parts, next)
}

func appendUnique(in []string, v string) []string {
	for _, item := range in {
		if item == v {
			return in
		}
	}
	return append(in, v)
}

func copyMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func reqMeasure(req InvestigationRequest) string {
	if len(req.Measures) > 0 {
		return req.Measures[0]
	}
	return ""
}

// ListInvestigationRounds returns persisted coordinator rounds.
func (f *Factory) ListInvestigationRounds(id string) ([]model.InvestigationRound, error) {
	if _, err := f.getInvestigation(id); err != nil {
		return nil, err
	}
	return f.Store.ListRounds(id)
}

// ListInvestigationPartitions returns durable search partitions.
func (f *Factory) ListInvestigationPartitions(id string) ([]model.InvestigationPartition, error) {
	if _, err := f.getInvestigation(id); err != nil {
		return nil, err
	}
	return f.Store.ListPartitions(id)
}
