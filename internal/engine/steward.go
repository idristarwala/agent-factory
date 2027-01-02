package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	buildShards     = 8
	teamReplies     = 2
	maxCaseTokens   = 2_000_000
	maxCaseSeconds  = 3600
	defaultMinSkill = 0.10
)

// answerRetries are the pauses before a past case that got no answer is tried again.
var answerRetries = []time.Duration{time.Second, 4 * time.Second, 15 * time.Second}

const maxStewardDetectorCandidates = 5

func (f *Factory) stewardDomain(ctx context.Context, in BuildSwarmInput, draft stewardDraftDomain, answers []string, fields []model.AnswerField) (*domains.Domain, []string, error) {
	if draft.Skill == "" {
		return nil, nil, fmt.Errorf("the design has no skill")
	}
	if len(answers) == 0 && len(fields) == 0 {
		answers = draft.Answers
	}
	if len(answers) == 0 && len(fields) == 0 && !in.Investigation() {
		return nil, nil, fmt.Errorf("the design has no allowed_answers")
	}
	names := map[string]bool{}
	var sources []map[string]any
	for _, item := range in.Cases {
		for _, ev := range item.Evidence {
			if !names[ev.Name] {
				names[ev.Name] = true
				sources = append(sources, map[string]any{"name": ev.Name})
			}
		}
	}
	sort.Slice(sources, func(i, j int) bool { return fmt.Sprint(sources[i]["name"]) < fmt.Sprint(sources[j]["name"]) })
	optional := false
	def := &domains.Domain{
		ID: first(in.DomainID, f.freeDomainID(first(draft.ID, slugID(in.Goal)))), Version: "0.1.0", Goal: in.Goal,
		CaseDefinition: first(draft.CaseDefinition, "case"), AllowedAnswers: answers, AnswerFields: fields, Skill: draft.Skill,
		Sources: sources, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		// The owner can decide and correct. No agent holds an authority.
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Risk:        "low", HMax: 0.05, SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, ExpertTimeLimit: 40,
		ExecutionMode: model.ModePractice, GovernanceMode: in.Governance, TeamMode: model.TeamSingle, Specialists: draft.Agents,
		SpecialistPolicy: model.SpecialistPolicy{
			MaxSpecialists: in.MaxAgents, MaxTotalTokens: 60000, MaxCostUSD: 2, MaxWallTimeSeconds: 180, RequireBaselineGate: &optional,
			MaxRounds: 2,
		},
	}
	def.WebSearch.Enabled = in.AllowsWebSearch(draft)
	policy := &def.SpecialistPolicy
	if len(draft.Agents) > 1 {
		def.SwarmPolicy.MaxReplies = teamReplies
	}
	if len(draft.Tools) > 0 {
		if calculate := grantable(draft.Tools, calculatingGrants()); len(calculate) > 0 {
			def.PatternVocab.Tasks = append(def.PatternVocab.Tasks, "forecasting")
			def.PatternVocab.Tools = append(def.PatternVocab.Tools, calculate...)
		}
		if investigateTools := grantable(draft.Tools, investigationGrants); len(investigateTools) > 0 {
			def.PatternVocab.Tasks = append(def.PatternVocab.Tasks, investigate.TaskName)
			def.PatternVocab.Tools = append(def.PatternVocab.Tools, investigateTools...)
			def.CodeMode.Enabled = true
		}
		// Every tool call is another turn that rereads the case.
		policy.MaxTotalTokens, policy.MaxTurnsPerSpecialist = 200000, 6
	}
	if in.Investigation() {
		def.PatternVocab.Tasks = appendUnique(def.PatternVocab.Tasks, investigate.TaskName)
		def.CaseDefinition = first(draft.CaseDefinition, "dataset")
		def.CodeMode.Enabled = true
		if draft.MaxToolSteps > 0 {
			def.MaxToolSteps = draft.MaxToolSteps
		}
	}
	// Preserve existing detectors and immutable version history across builds on the same domain.
	if existing, err := f.getDomain(def.ID); err == nil {
		if len(existing.PatternVocab.Detectors) > 0 {
			def.PatternVocab.Detectors = append([]model.PatternDetector{}, existing.PatternVocab.Detectors...)
			def.CodeMode.Enabled = true
		}
		if len(existing.PatternVocab.DetectorVersions) > 0 {
			def.PatternVocab.DetectorVersions = append([]model.PatternDetector{}, existing.PatternVocab.DetectorVersions...)
		}
	}
	var rejectedDetectors []string
	if len(draft.Detectors) > 0 {
		records := discovery.StripHiddenColumns(stewardDetectorRecords(in), f.storedHiddenColumns(def.ID))
		if len(records) >= 6 {
			if ctx == nil {
				ctx = context.Background()
			}
			now := f.Clock.NowISO()
			cands := draft.Detectors
			if len(cands) > maxStewardDetectorCandidates {
				rejectedDetectors = append(rejectedDetectors, fmt.Sprintf("only the first %d candidate detectors were evaluated; %d skipped", maxStewardDetectorCandidates, len(cands)-maxStewardDetectorCandidates))
				cands = cands[:maxStewardDetectorCandidates]
			}
			for _, cand := range cands {
				if err := ctx.Err(); err != nil {
					return nil, rejectedDetectors, err
				}
				probeDomain := model.Domain{ID: def.ID, PatternVocab: def.PatternVocab, CodeMode: def.CodeMode}
				res, btErr := discovery.BacktestDetectorModule(ctx, cand, probeDomain, records, 0, now)
				if btErr != nil {
					rejectedDetectors = append(rejectedDetectors, fmt.Sprintf("%s: %s", first(cand.ID, cand.Mechanism), btErr.Error()))
					continue
				}
				if !res.Kept {
					rejectedDetectors = append(rejectedDetectors, fmt.Sprintf("%s: %s", first(cand.ID, cand.Mechanism), res.Reason))
					continue
				}
				promoted, pErr := discovery.PromoteDetectorVersion(&def.PatternVocab, res.Detector, res.Score, now)
				if pErr != nil {
					rejectedDetectors = append(rejectedDetectors, fmt.Sprintf("%s: %s", first(cand.ID, cand.Mechanism), pErr.Error()))
					continue
				}
				def.CodeMode.Enabled = true
				toolName := DetectorToolName(promoted.ID)
				for i := range def.Specialists {
					if len(def.Specialists[i].Tools) > 0 {
						def.Specialists[i].Tools = appendUnique(def.Specialists[i].Tools, toolName)
					}
				}
			}
		}
	}
	for _, agent := range draft.Agents {
		if len(agent.After) > 0 {
			// Agents that wait for others take longer and read more.
			policy.MaxTotalTokens, policy.MaxWallTimeSeconds = max(policy.MaxTotalTokens, 120000), 360
		}
	}
	// Every agent reads the whole case, so a long case needs higher limits.
	if need := caseRoom(in.Cases, len(draft.Agents), policy.MaxTurnsPerSpecialist); need > policy.MaxTotalTokens {
		policy.MaxWallTimeSeconds = min(policy.MaxWallTimeSeconds*float64(need)/float64(policy.MaxTotalTokens), maxCaseSeconds)
		policy.MaxTotalTokens = need
	}
	return def, rejectedDetectors, domains.ValidateDefinition(def)
}

// caseRoom is how many tokens a team needs for the longest of the cases: enough
// for each agent and the coordinator to read it, think about it and reply to
// others. The limit in USD still holds.
func caseRoom(cases []LabeledCase, agents, turns int) int {
	longest := 0
	for _, item := range cases {
		longest = max(longest, len(toolResultText(caseInput(item)))+imageChars*len(item.Images))
	}
	const charsPerToken, readings = 3, 10
	return min(longest/charsPerToken*max(readings, 2*turns)*(agents+1), maxCaseTokens)
}

// tryDefinition loads the design into a throwaway factory, so a broken one
// never reaches the person's own.
func (f *Factory) tryDefinition(ctx context.Context, def *domains.Domain) error {
	_, cleanup, err := f.stewardScratch(ctx, def, false, nil)
	if err != nil {
		return err
	}
	cleanup()
	return nil
}

func (f *Factory) stewardScratch(ctx context.Context, def *domains.Domain, team bool, rules []model.Lesson) (*Factory, func(), error) {
	dir, err := os.MkdirTemp("", "af-build-*")
	if err != nil {
		return nil, nil, err
	}
	st, err := store.OpenThrowaway(filepath.Join(dir, "build.db"))
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	scratch, err := openWith(st, f.Provider, f.Clock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup := func() {
		_ = scratch.Close()
		_ = os.RemoveAll(dir)
	}
	scratch.traceCtx, scratch.throwaway = obs.Detach(ctx), true
	budget := budgetFrom(ctx)
	scratch.build, scratch.Provider = budget, budget.Charge(f.Provider, teamCalls)
	scratch.Roles = providers.RoleSet{
		Default: budget.Charge(f.Roles.Default, teamCalls), Worker: budget.Charge(f.Roles.Worker, teamCalls),
		Steward: budget.Charge(f.Roles.Steward, teamCalls), Judge: budget.Charge(f.Roles.Judge, teamCalls),
		Verifier: budget.Charge(f.Roles.Verifier, teamCalls),
	}
	copied := *def
	// The steward learns from the mistakes made here, and the web may hold the answers.
	copied.WebSearch.Enabled = false
	if copied.SpendingLimit >= copied.SpecialistPolicy.MaxCostUSD {
		// The build's own budget is the limit here. The throwaway domain sets
		// aside money per case, and would refuse cases the build can still pay for.
		copied.SpendingLimit *= 2
	}
	if team {
		copied.TeamMode = model.TeamSpecialists
	}
	if _, _, err := scratch.LoadDomainDefinitionFromAPI("", &copied, nil); err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := scratch.installRules(def.ID, rules); err != nil {
		cleanup()
		return nil, nil, err
	}
	return scratch, cleanup, nil
}

// scoreDefinition answers cases in throwaway factories and counts the right answers.
func (f *Factory) scoreDefinition(ctx context.Context, def *domains.Domain, rules []model.Lesson, cases []LabeledCase, team bool) model.SwarmScore {
	return f.scoreCases(ctx, def.ID, cases, team, func() (*Factory, func(), error) { return f.stewardScratch(ctx, def, team, rules) })
}

// scoreCases spreads the cases over several throwaway factories.
func (f *Factory) scoreCases(ctx context.Context, domainID string, cases []LabeledCase, team bool, open func() (*Factory, func(), error)) model.SwarmScore {
	cases = f.openImages(ctx, cases)
	shards := buildShards
	if len(cases) < shards {
		shards = len(cases)
	}
	parts := make([]model.SwarmScore, shards)
	var wg sync.WaitGroup
	for shard := 0; shard < shards; shard++ {
		var own []LabeledCase
		var keys []string
		for i := shard; i < len(cases); i += shards {
			own = append(own, cases[i])
			keys = append(keys, caseNearKey(cases[i], i))
		}
		wg.Add(1)
		go func(shard int, own []LabeledCase, keys []string) {
			defer wg.Done()
			parts[shard] = f.scoreShard(ctx, domainID, own, keys, team, open)
		}(shard, own, keys)
	}
	wg.Wait()
	return addScores(parts...)
}

func (f *Factory) scoreShard(ctx context.Context, domainID string, cases []LabeledCase, keys []string, team bool, open func() (*Factory, func(), error)) model.SwarmScore {
	score := model.SwarmScore{Total: len(cases), Near: map[string]float64{}}
	for _, item := range cases {
		want, _ := asStructuredMap(item.Expected)
		score.Fields += len(want)
	}
	nearKey := func(i int, item LabeledCase) string {
		if i < len(keys) && keys[i] != "" {
			return keys[i]
		}
		return fmt.Sprintf("%d", i)
	}
	scratch, cleanup, err := open()
	if err != nil {
		score.Errors = len(cases)
		for i, item := range cases {
			score.Near[nearKey(i, item)] = 0
			score.Misses = append(score.Misses, model.SwarmMiss{CaseID: item.ID, Expected: item.Expected, Error: err.Error()})
		}
		return score
	}
	defer cleanup()
	d, err := scratch.getDomain(domainID)
	if err != nil {
		score.Errors = len(cases)
		for i, item := range cases {
			score.Near[nearKey(i, item)] = 0
		}
		return score
	}
	score.Numbers = len(cases) * len(numberFields(d))
	for i, item := range cases {
		prop, caseID, err := scratch.answerPastCase(ctx, d, item, fmt.Sprintf("past-%d", i))
		for try := 0; err != nil && try < len(answerRetries) && ctx.Err() == nil; try++ {
			// A dropped connection or a busy provider is not a wrong answer. A
			// refused reply gets one more chance, then counts as one.
			// After two cases without an answer the provider is down, so stop waiting.
			if (!gotNoAnswer(err) && try > 0) || score.Errors >= 2 {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(answerRetries[try]):
			}
			prop, caseID, err = scratch.answerPastCase(ctx, d, item, fmt.Sprintf("past-%d-again-%d", i, try))
		}
		if err == nil {
			score.FieldsCorrect += matchingFields(prop.Answer, item.Expected)
			near, exact := closeness(d, prop.Answer, item.Expected)
			score.Closeness, score.NumbersExact = score.Closeness+near, score.NumbersExact+exact
			score.Near[nearKey(i, item)] = near
		} else {
			score.Near[nearKey(i, item)] = 0
		}
		if err == nil && pastAnswerMatches(d, prop.Answer, item.Expected) {
			score.Correct++
			continue
		}
		miss := model.SwarmMiss{CaseID: item.ID, Input: caseInput(item), Expected: item.Expected, Got: prop.Answer}
		if err != nil {
			miss.Error = err.Error()
			if gotNoAnswer(err) {
				score.Errors++
			}
		}
		if team && caseID != "" {
			miss.Reports = scratch.teamReports(caseID)
		}
		score.Misses = append(score.Misses, miss)
	}
	if used, err := scratch.Store.UsageTotals(""); err == nil {
		score.Tokens, score.CostUSD = int(used["total_tokens"]), used["cost"]
	}
	return score
}

func (f *Factory) answerPastCase(ctx context.Context, d model.Domain, item LabeledCase, itemID string) (model.Proposal, string, error) {
	if err := ctx.Err(); err != nil {
		return model.Proposal{}, "", err
	}
	auto := false
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: itemID, AutoAdvance: &auto, Input: item.Input, Evidence: item.Evidence, Images: item.Images, Unattended: true})
	if err != nil {
		return model.Proposal{}, "", err
	}
	prop, err := f.Propose(c.ID, "")
	return prop, c.ID, err
}

func (f *Factory) teamReports(caseID string) []map[string]any {
	traces, err := f.ListSpecialistTraces(caseID, "")
	if err != nil || len(traces) == 0 {
		return nil
	}
	var out []map[string]any
	for _, run := range traces[len(traces)-1].Runs {
		report := map[string]any{"agent": first(run.Agent, run.Role), "report": runContribution(run)}
		if run.Status != "completed" {
			report["stopped"] = first(run.Detail, run.Status)
		}
		if len(run.Asks) > 0 {
			report["asks"] = run.Asks
		}
		if len(run.Answers) > 0 {
			report["answers"] = run.Answers
		}
		out = append(out, report)
	}
	return out
}

// adoptDefinition loads the design into the person's factory. A team that beat
// one agent runs; any other design runs as one agent.
func (f *Factory) adoptDefinition(in BuildSwarmInput, def *domains.Domain, build model.SwarmBuild) (model.Domain, error) {
	final := *def
	final.SpecialistPolicy.RequireBaselineGate = nil
	if build.Team != nil && !build.TeamKept {
		final.Specialists = nil
	}
	if len(final.Specialists) > 0 {
		// An unproven team waits at the baseline gate until past cases show it helps.
		final.TeamMode = model.TeamSpecialists
	} else {
		final.TeamMode = model.TeamSingle
	}
	prev, prevErr := f.getDomain(final.ID)
	if prevErr == nil && in.Investigation() {
		// The pack may have been replaced while the steward worked.
		if !investigationDomain(prev) || len(prev.Specialists) > 0 && !stewardStaffed(prev) {
			return prev, fmt.Errorf("domain %s changed while its agents were designed and now names its own agents or answers cases", prev.ID)
		}
		return f.staffPack(prev, &final)
	}
	if prevErr == nil {
		final.ExecutionMode, final.UnitCosts = prev.ExecutionMode, prev.UnitCosts
		// The owner may have changed these while the steward worked.
		final.SpendingLimit, final.UnlimitedSpending = prev.SpendingLimit, prev.UnlimitedSpending
		final.GovernanceMode = domainGovernanceMode(prev)
	}
	final.Hash = ""
	version, err := canonical.Hash(final)
	if err != nil {
		return model.Domain{}, err
	}
	final.Hash = version
	d, _, err := f.LoadDomainDefinitionFromAPI(buildCaller(in.ActorID), &final, nil)
	if err != nil {
		return d, err
	}
	if !build.TeamKept {
		if d.BaselineGate == nil {
			return d, nil
		}
		// The gate was opened for the team that this design replaces.
		d.BaselineGate, d.TeamMode = nil, model.TeamSingle
		d.TeamOverrideReason, d.TeamOverriddenBy = "", ""
		return d, f.save("domain", d.ID, d)
	}
	d.BaselineGate = &model.BaselineGate{
		Status: model.GatePassed, DomainID: d.ID, EvaluatedAt: f.Clock.NowISO(), Fingerprint: d.DomainVersion,
	}
	if build.Team != nil {
		d.BaselineGate.CaseCount = build.Team.Total
		d.BaselineGate.SingleAccuracy, d.BaselineGate.SpecialistAccuracy = build.Single.Rate(), build.Team.Rate()
		d.BaselineGate.AccuracyDelta = build.Team.Rate() - build.Single.Rate()
	}
	d.TeamMode = model.TeamSpecialists
	return d, f.save("domain", d.ID, d)
}

func (f *Factory) freeDomainID(base string) string {
	base = first(base, "goal")
	id := base
	for n := 2; ; n++ {
		if _, err := f.getDomain(id); err != nil {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// CaseResult is one answered case and what each agent reported.
type CaseResult struct {
	CaseID     string           `json:"case_id"`
	ProposalID string           `json:"proposal_id,omitempty"`
	Answer     any              `json:"answer,omitempty"`
	Reasons    []string         `json:"reasons,omitempty"`
	Reports    []map[string]any `json:"reports,omitempty"`
	// Rules are the rules the answer followed and where each came from.
	Rules []model.RuleRef `json:"rules,omitempty"`
	Error string          `json:"error,omitempty"`
}

// RunCase admits one plain record and answers it. The answer waits for review like any other.
func (f *Factory) RunCase(domainID string, record map[string]any) (CaseResult, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return CaseResult{}, err
	}
	auto := false
	item := f.openImages(f.baseContext(), []LabeledCase{withEvidence(LabeledCase{Input: record})})[0]
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: ids.New("item"), AutoAdvance: &auto, Input: item.Input, Evidence: item.Evidence, Images: item.Images, Unattended: true})
	if err != nil {
		return CaseResult{}, err
	}
	out := CaseResult{CaseID: c.ID}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return out, err
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		return out, err
	}
	out.ProposalID, out.Answer, out.Reasons, out.Reports = prop.ID, prop.Answer, prop.Reasons, f.teamReports(c.ID)
	out.Rules = prop.Rules
	return out, nil
}
