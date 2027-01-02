package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

type SpecialistCall struct {
	DryRun bool
	Ctx    context.Context
}

func (c SpecialistCall) context() context.Context {
	if c.Ctx != nil {
		return c.Ctx
	}
	return context.Background()
}

const (
	defaultMaxSpecialists        = 4
	defaultMaxTotalTokens        = 16000
	defaultMaxCostUSD            = 2.0
	defaultMaxTurnsPerSpecialist = 4
	defaultMaxWallTimeSeconds    = 60.0
	defaultMinHeldOutCases       = 1
)

func NormalizeSpecialistPolicy(p model.SpecialistPolicy) model.SpecialistPolicy {
	if p.MaxSpecialists <= 0 {
		p.MaxSpecialists = defaultMaxSpecialists
	}
	if p.MaxTotalTokens <= 0 {
		p.MaxTotalTokens = defaultMaxTotalTokens
	}
	if p.MaxCostUSD <= 0 {
		p.MaxCostUSD = defaultMaxCostUSD
	}
	if p.MaxTurnsPerSpecialist <= 0 {
		p.MaxTurnsPerSpecialist = defaultMaxTurnsPerSpecialist
	}
	if p.MaxWallTimeSeconds <= 0 {
		p.MaxWallTimeSeconds = defaultMaxWallTimeSeconds
	}
	if p.MinHeldOutCases <= 0 {
		p.MinHeldOutCases = defaultMinHeldOutCases
	}
	if p.Synthesize == "" {
		p.Synthesize = "coordinator"
	}
	if p.MaxConcurrency <= 0 {
		p.MaxConcurrency = p.MaxSpecialists
	}
	if p.MaxConcurrency < 1 {
		p.MaxConcurrency = 1
	}
	return p
}

// casePolicy is a team's policy for one case. A domain without a spending limit
// has none for a case either. Tokens, turns and time stay limited.
func casePolicy(d model.Domain) model.SpecialistPolicy {
	policy := NormalizeSpecialistPolicy(d.SpecialistPolicy)
	if d.UnlimitedSpending {
		policy.MaxCostUSD = model.NoLimitUSD
	}
	return policy
}

func RequireBaselineGate(p model.SpecialistPolicy) bool {
	if p.RequireBaselineGate == nil {
		return true
	}
	return *p.RequireBaselineGate
}

func (r *Runner) SpecialistTeamActive(d model.Domain) bool {
	if d.TeamMode != model.TeamSpecialists {
		return false
	}
	if !RequireBaselineGate(d.SpecialistPolicy) {
		return true
	}
	if d.BaselineGate == nil {
		return false
	}
	return d.BaselineGate.Status == model.GatePassed || d.BaselineGate.Status == model.GateOverridden
}

type SpecialistBudget struct {
	mu        sync.Mutex
	Policy    model.SpecialistPolicy
	Started   time.Time
	tokens    int
	cost      float64
	spawned   int
	reserved  int
	exhausted bool
	reason    string
	capped    bool
	usage     providers.Usage
	// agents is what each agent used on this case. An agent that is woken to reply
	// goes on from there, so its own limits hold for the whole case.
	agents map[string]agentUse
}

type agentUse struct {
	tokens        int
	cost, seconds float64
}

func (b *SpecialistBudget) usedBy(agent string) agentUse {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.agents[agent]
}

func (b *SpecialistBudget) setUsedBy(agent string, used agentUse) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.agents == nil {
		b.agents = map[string]agentUse{}
	}
	b.agents[agent] = used
}

func (b *SpecialistBudget) hitWall() bool {
	if b.Policy.MaxWallTimeSeconds <= 0 {
		return false
	}
	return time.Since(b.Started).Seconds() > b.Policy.MaxWallTimeSeconds
}

func (b *SpecialistBudget) canSpawnSafe() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.canSpawn()
}

func (b *SpecialistBudget) snapshot() (tokens int, cost float64, spawned int, exhausted bool, reason string, usage providers.Usage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tokens, b.cost, b.spawned, b.exhausted, b.reason, b.usage
}

func (b *SpecialistBudget) canSpawn() bool {
	if b.exhausted {
		return false
	}
	if b.spawned+b.reserved >= b.Policy.MaxSpecialists {
		b.exhausted = true
		b.reason = "max_specialists"
		return false
	}
	if b.tokens >= b.Policy.MaxTotalTokens {
		b.exhausted = true
		b.reason = "max_total_tokens"
		return false
	}
	if b.cost >= b.Policy.MaxCostUSD {
		b.exhausted = true
		b.reason = "max_cost_usd"
		return false
	}
	if b.hitWall() {
		b.exhausted = true
		b.reason = "max_wall_time"
		return false
	}
	return true
}

func (b *SpecialistBudget) add(tokens int, cost float64) {
	b.addUsage(providers.Usage{TotalTokens: tokens}, cost)
}

func (b *SpecialistBudget) reserve() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.canSpawn() {
		return false
	}
	b.reserved++
	return true
}

func (b *SpecialistBudget) releaseReserve() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reserved > 0 {
		b.reserved--
	}
}

func (b *SpecialistBudget) commitSpawn() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reserved > 0 {
		b.reserved--
	}
	b.spawned++
}

// localWork stands for merging answers without a model. It counts toward the
// token limit but adds nothing to a charge the provider reported.
var localWork = providers.Usage{TotalTokens: 4, Unpriced: providers.UnpricedTokens{Summed: true}}

func (b *SpecialistBudget) addUsage(usage providers.Usage, cost float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tokens := usage.TotalTokens
	if tokens == 0 {
		tokens = usage.PromptTokens + usage.CompletionTokens
	}
	if tokens <= 0 {
		tokens = 1
	}
	b.tokens += tokens
	b.cost += cost
	usage.TotalTokens = tokens
	b.usage = providers.AddUsage(b.usage, usage)
	if b.tokens > b.Policy.MaxTotalTokens {
		b.exhausted = true
		b.reason = "max_total_tokens"
	}
	if b.cost > b.Policy.MaxCostUSD {
		b.exhausted = true
		b.reason = "max_cost_usd"
	}
	if b.hitWall() {
		b.exhausted = true
		b.reason = "max_wall_time"
	}
}

type specialistOutcome struct {
	index int
	run   model.SpecialistRun
	err   error
}

func (r *Runner) RunSpecialistsBounded(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, planned []model.SpecialistTemplate, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) ([]model.SpecialistRun, []model.SpecialistRun, error) {
	n := len(planned)
	results := make([]specialistOutcome, n)
	limit := policy.MaxConcurrency
	if limit < 1 {
		limit = 1
	}
	if limit > n && n > 0 {
		limit = n
	}
	ctx, cancel := context.WithCancel(call.context())
	defer cancel()
	ready := make([]bool, n)
	for i, spec := range planned {
		if ctx.Err() != nil {
			break
		}
		if !budget.reserve() {
			break
		}
		if !call.DryRun {
			mention := "@" + first(spec.ID, spec.Role)
			if _, err := r.AppendBoard(c, d, "coordinator", "coordinator", model.BoardKindHandoff, "handoff "+mention+" scoped brief", []string{first(spec.ID, spec.Role)}, nil, model.TokenUsage{}, false); err != nil {
				budget.releaseReserve()
				budget.mu.Lock()
				budget.exhausted = true
				budget.reason = first(budget.reason, "max_board_rounds")
				budget.mu.Unlock()
				results[i] = specialistOutcome{index: i, run: model.SpecialistRun{Agent: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Status: "budget_exhausted", Detail: "max_board_rounds"}}
				break
			}
			_, _ = r.WakeSpecialist(c, spec, false)
		}
		ready[i] = true
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var fatalMu sync.Mutex
	var fatal error
	for i, spec := range planned {
		if !ready[i] {
			continue
		}
		wg.Add(1)
		go func(i int, spec model.SpecialistTemplate) {
			defer wg.Done()
			defer budget.commitSpawn()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i] = specialistOutcome{index: i, run: model.SpecialistRun{Agent: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Status: "cancelled", Detail: ctx.Err().Error()}}
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				results[i] = specialistOutcome{index: i, run: model.SpecialistRun{Agent: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Status: "cancelled", Detail: ctx.Err().Error()}}
				return
			}
			local := call
			local.Ctx = ctx
			run := r.RunSpecialist(c, d, req, facts, lessons, spec, policy, budget, local)
			if err := r.ValidateSpecialistContribution(c, d, spec, run, call.DryRun); err != nil {
				run.Status = "failed"
				run.Detail = err.Error()
				fatalMu.Lock()
				if fatal == nil {
					fatal = err
					cancel()
				}
				fatalMu.Unlock()
				results[i] = specialistOutcome{index: i, run: run, err: err}
				return
			}
			if !call.DryRun {
				_, _ = r.AppendBoard(c, d, first(spec.ID, spec.Role), first(spec.Role, spec.ID), model.BoardKindFinding, fmt.Sprintf("%s finding: %v", first(spec.Role, spec.ID), RunContribution(run)), nil, nil, run.Usage, false)
				_ = r.ParkSpecialist(c, d, spec, false)
				r.RecordRosterUsage(c, spec, run.Usage, "idle", "parked", false)
			}
			results[i] = specialistOutcome{index: i, run: run}
		}(i, spec)
	}
	wg.Wait()
	var outputs, runs []model.SpecialistRun
	for i := range results {
		if results[i].run.Role == "" && results[i].run.Status == "" {
			// Agents that a limit left out stay on record, so nobody blames their work.
			_, _, _, _, reason, _ := budget.snapshot()
			if call.context().Err() != nil {
				reason = "max_wall_time_seconds"
			}
			runs = append(runs, model.SpecialistRun{
				Agent: first(planned[i].ID, planned[i].Role), Role: first(planned[i].Role, planned[i].ID), Status: "budget_exhausted", Detail: first(reason, "the case was stopped"),
			})
			continue
		}
		runs = append(runs, results[i].run)
		if results[i].err == nil && results[i].run.Status != "cancelled" {
			outputs = append(outputs, results[i].run)
		}
	}
	if seed := d.SwarmPolicy; seed.ShareFindings {
		_ = seed
	}
	return outputs, runs, fatal
}

func (r *Runner) ProposeWithSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return r.ProposeWithSpecialistsCall(c, d, req, facts, lessons, SpecialistCall{})
}

func (r *Runner) proposeWithSpecialistsCall(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, call SpecialistCall) (providers.Response, error) {
	policy := casePolicy(d)
	ctx := call.context()
	if policy.MaxWallTimeSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(policy.MaxWallTimeSeconds*float64(time.Second)))
		defer cancel()
	}
	call.Ctx = ctx
	budget := &SpecialistBudget{Policy: policy, Started: time.Now()}
	trace := model.SpecialistTrace{
		ID: ids.New("spc"), CaseID: c.ID, DomainID: d.ID, CreatedAt: r.host.Clock().NowISO(), Runs: []model.SpecialistRun{},
	}
	planned := r.PlanSpecialists(c, d, req, facts, lessons, budget, call)
	if err := ValidateSpecialistOwnership(planned); err != nil {
		return providers.Response{}, r.host.Refuse("Propose", err.Error())
	}
	r.BeginSwarmCase(c, d, mergeSpecialists(d.Specialists, planned), call.DryRun)
	talk := &TeamTalk{R: r, C: c, D: d, Req: req, Facts: facts, Lessons: lessons, Policy: policy, Budget: budget, Call: call, Left: d.SwarmPolicy.MaxReplies}
	outputs, runs, fatal := r.RunTeam(c, d, req, facts, lessons, planned, policy, budget, call)
	if fatal == nil {
		outputs, runs = talk.Settle(planned, outputs, runs, asksOf(runs))
	}
	trace.Runs = append(trace.Runs, runs...)
	if fatal != nil {
		if !call.DryRun {
			_ = r.SaveSpecialistTrace(c, trace)
		}
		return providers.Response{}, fatal
	}
	for round := 2; round <= policy.MaxRounds; round++ {
		added, asks := r.AddSpecialists(c, d, req, planned, WithLostRuns(outputs, runs), budget, call)
		before := len(runs)
		outputs, runs = talk.Settle(planned, outputs, runs, asks)
		trace.Runs = append(trace.Runs, runs[before:]...)
		if len(added) == 0 {
			break
		}
		planned = append(planned, added...)
		r.ExtendRoster(c, added, call.DryRun)
		moreOutputs, moreRuns, moreFatal := r.RunSpecialistsBounded(c, d, req, facts, lessons, added, policy, budget, call)
		outputs, runs = append(outputs, moreOutputs...), append(runs, moreRuns...)
		trace.Runs = append(trace.Runs, moreRuns...)
		if moreFatal != nil {
			if !call.DryRun {
				_ = r.SaveSpecialistTrace(c, trace)
			}
			return providers.Response{}, moreFatal
		}
	}
	budget.mu.Lock()
	if budget.capped {
		budget.exhausted = true
		if budget.reason == "" {
			budget.reason = "max_specialists"
		}
	}
	budget.mu.Unlock()
	tokens, cost, spawned, exhausted, reason, usage := budget.snapshot()
	trace.Spawned = spawned
	trace.TotalTokens = tokens
	trace.TotalCost = cost
	trace.WallTimeMS = time.Since(budget.Started).Milliseconds()
	trace.BudgetExhausted = exhausted
	trace.ExhaustedReason = reason
	if exhausted {
		r.host.Event("budget_exhausted", map[string]any{
			"case_id": c.ID, "domain_id": d.ID, "reason": reason,
			"spawned": spawned, "tokens": tokens, "cost": cost,
		})
	}
	parsed, _, err := r.SynthesizeSpecialists(c, d, req, facts, lessons, outputs, policy, budget, call)
	trace.TotalTokens, trace.TotalCost, _, _, _, usage = budget.snapshot()
	if err != nil {
		if !call.DryRun {
			_ = r.SaveSpecialistTrace(c, trace)
		}
		return providers.Response{Usage: usage}, err
	}
	if parsed == nil {
		trace.DegradedToSingle = true
		resp, singleErr := r.ProposeWithTools(c, d, req, facts, lessons)
		trace.SynthesizedAnswer = nil
		if resp.Parsed != nil {
			trace.SynthesizedAnswer = resp.Parsed["answer"]
		}
		if !call.DryRun {
			_ = r.SaveSpecialistTrace(c, trace)
		}
		resp.Usage = AddUsageToProvider(usage, resp.Usage)
		return resp, singleErr
	}
	trace.SynthesizedAnswer = parsed["answer"]
	if !call.DryRun {
		if err := r.SaveSpecialistTrace(c, trace); err != nil {
			return providers.Response{}, err
		}
	}
	text, _ := canonical.JSON(parsed)
	return providers.Response{Text: string(text), Parsed: parsed, Usage: usage}, nil
}

func AddUsageToProvider(a providers.Usage, b providers.Usage) providers.Usage {
	return providers.AddUsage(a, b)
}

func (r *Runner) SaveSpecialistTrace(c model.Case, trace model.SpecialistTrace) error {
	if err := r.host.Save("specialist_trace", trace.ID, trace); err != nil {
		return err
	}
	fresh, err := r.host.GetCase(c.ID)
	if err != nil {
		return err
	}
	fresh = taintFromWeb(fresh, trace.Runs)
	fresh.SpecialistTraceID = trace.ID
	fresh.TeamMode = model.TeamSpecialists
	fresh.UpdatedAt = r.host.Clock().NowISO()
	return r.host.Save("case", fresh.ID, fresh)
}

func (r *Runner) planSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, budget *SpecialistBudget, call SpecialistCall) []model.SpecialistTemplate {
	templates := append([]model.SpecialistTemplate{}, d.Specialists...)
	steward := r.host.ProviderFor(providers.RoleSteward)
	if steward.Name() != "offline" && budget.canSpawnSafe() {
		planReq := r.CoordinatorRequest(d, req, call)
		resp, err := steward.Complete(call.context(), planReq)
		r.host.RecordModelCall(d.ID, "coordinator", steward, resp)
		budget.addUsage(resp.Usage, r.host.UsageCostFor(d, resp.Usage, 0, steward))
		if resp.Parsed == nil {
			resp.Parsed = providers.ExtractJSONObject(resp.Text)
		}
		if err == nil && resp.Parsed != nil {
			if extra := reportLike(d.Specialists, specialistsFromParsed(resp.Parsed)); len(extra) > 0 {
				r.holdModelTiers(c, d, extra, call)
				templates = mergeSpecialists(templates, extra)
			}
		}
	}
	if len(templates) == 0 {
		templates = []model.SpecialistTemplate{{
			ID: "analyst", Role: "analyst", Prompt: "Inspect the snapshot and propose the domain answer.",
		}}
	}
	if len(templates) > budget.Policy.MaxSpecialists {
		templates = templates[:budget.Policy.MaxSpecialists]
		budget.capped = true
	}
	return templates
}

// withLostRuns adds the agents that left no report, so the coordinator knows
// what is missing and why.
func WithLostRuns(outputs, runs []model.SpecialistRun) []model.SpecialistRun {
	heard := map[string]bool{}
	for _, run := range outputs {
		heard[first(run.Agent, run.Role)] = true
	}
	out := slices.Clone(outputs)
	for _, run := range runs {
		if who := first(run.Agent, run.Role); !heard[who] {
			heard[who] = true
			out = append(out, run)
		}
	}
	return out
}

// addSpecialists shows the coordinator what the team reported and returns the
// new agents it wants for this case. Agents that already ran are not repeated.
func (r *Runner) addSpecialists(c model.Case, d model.Domain, req providers.Request, planned []model.SpecialistTemplate, runs []model.SpecialistRun, budget *SpecialistBudget, call SpecialistCall) ([]model.SpecialistTemplate, []model.TeamQuestion) {
	steward := r.host.ProviderFor(providers.RoleSteward)
	room := budget.Policy.MaxSpecialists - len(planned)
	talking := d.SwarmPolicy.MaxReplies > 0
	if _, _, _, exhausted, _, _ := budget.snapshot(); steward.Name() == "offline" || exhausted || (room <= 0 && !talking) || (room > 0 && !budget.canSpawnSafe()) {
		return nil, nil
	}
	reports := make([]map[string]any, 0, len(runs))
	for _, run := range runs {
		report := map[string]any{"role": run.Role, "status": run.Status, "report": RunContribution(run)}
		if run.Status != "completed" && run.Detail != "" {
			report["why"] = run.Detail
		}
		reports = append(reports, report)
	}
	review := r.CoordinatorRequest(d, req, call)
	ask := redact.Text("The team has reported. Add agents only for a gap or a contradiction that would change the answer, and only new roles. Return an empty specialists array when the reports are enough. Reports: " + fmt.Sprint(reports))
	if talking {
		ask += redact.Text(" When two reports disagree, or a report skipped something the answer depends on, ask the agent that can settle it in questions. Otherwise leave questions empty.")
		review.JSONSchema = withQuestions(review.JSONSchema)
	}
	review.Instructions += "\n" + ask
	if len(review.Messages) > 0 {
		review.Messages = append(review.Messages, providers.Message{Role: "user", Content: ask})
	}
	resp, err := steward.Complete(call.context(), review)
	r.host.RecordModelCall(d.ID, "coordinator", steward, resp)
	budget.addUsage(resp.Usage, r.host.UsageCostFor(d, resp.Usage, 0, steward))
	if resp.Parsed == nil {
		resp.Parsed = providers.ExtractJSONObject(resp.Text)
	}
	if err != nil || resp.Parsed == nil {
		return nil, nil
	}
	asks := questionsFrom("coordinator", resp.Parsed)
	if room <= 0 {
		return nil, asks
	}
	created := reportLike(d.Specialists, specialistsFromParsed(resp.Parsed))
	r.holdModelTiers(c, d, created, call)
	merged := mergeSpecialists(planned, created)
	added := merged[len(mergeSpecialists(planned, nil)):]
	if len(added) > room {
		added = added[:room]
	}
	if len(added) > 0 && !call.DryRun {
		r.host.Event("specialists_added", map[string]any{"case_id": c.ID, "domain_id": d.ID, "count": len(added)})
	}
	return added, asks
}

// holdModelTiers keeps the model tier the coordinator gave an agent when the
// domain's policy allows it. Any other agent still joins, on the default model,
// and the refusal is recorded.
func (r *Runner) holdModelTiers(c model.Case, d model.Domain, created []model.SpecialistTemplate, call SpecialistCall) {
	for i := range created {
		tier, err := d.SpecialistPolicy.CheckModelTier(created[i].ModelTier)
		if err != nil && !call.DryRun {
			r.host.Event("model_tier_refused", map[string]any{
				"case_id": c.ID, "domain_id": d.ID, "agent": first(created[i].ID, created[i].Role), "model_tier": created[i].ModelTier, "detail": err.Error(),
			})
		}
		created[i].ModelTier = tier
	}
}

// reportLike gives agents created during a run the same output contract as the
// domain's own team.
func reportLike(team, created []model.SpecialistTemplate) []model.SpecialistTemplate {
	for i := range created {
		created[i].CreatedBy = "coordinator"
	}
	for _, spec := range team {
		if spec.Reports != model.ReportsFinding {
			return created
		}
	}
	if len(team) == 0 {
		return created
	}
	for i := range created {
		created[i].Reports = model.ReportsFinding
	}
	return created
}

// coordinatorRequest asks for a team. The case's own answer contract is dropped,
// because a strict answer schema leaves no room for a list of specialists.
func (r *Runner) CoordinatorRequest(d model.Domain, req providers.Request, call SpecialistCall) providers.Request {
	req.Purpose = providers.PurposeCoordinate
	req.AllowedAnswers, req.AnswerFields = nil, nil
	req.JSONSchema, req.JSONSchemaName = specialistPlanSchema(), "agent_factory_team"
	req.Tools = nil
	req.Instructions = redact.Text(req.Instructions + "\nYou are the coordinator. Spawn only the specialists needed for this case. Do not request mutating tools. An agent's model_tier can be empty for the default model, or one of " + strings.Join(d.SpecialistPolicy.Tiers(), ", ") + ".")
	if len(r.host.WebSearchTools(d)) > 0 && !r.host.AsOfActive(call.context()) {
		req.Instructions += " Agents here can search the web, but an agent you add can do so only when its tools list names web_search. It then has only the tools on that list."
	}
	if len(req.Messages) > 0 {
		req.Messages = append(append([]providers.Message{}, req.Messages...), providers.Message{Role: "user", Content: providers.CoordinatePrompt})
	}
	return req
}

func specialistPlanSchema() map[string]any {
	text := map[string]any{"type": "string"}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"specialists"},
		"properties": map[string]any{"specialists": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object", "additionalProperties": false,
				"required": []any{"id", "role", "prompt", "tools", "model_tier"},
				"properties": map[string]any{
					"id": text, "role": text, "prompt": text,
					"tools":      map[string]any{"type": "array", "items": text},
					"model_tier": text,
				},
			},
		}},
	}
}

func specialistsFromParsed(parsed map[string]any) []model.SpecialistTemplate {
	raw, ok := parsed["specialists"]
	if !ok {
		return nil
	}
	var out []model.SpecialistTemplate
	for _, item := range anySlice(raw) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		spec := model.SpecialistTemplate{
			ID: asString(m["id"]), Role: asString(m["role"]), Prompt: asString(m["prompt"]),
			Tools: stringSlice(m["tools"]), ModelTier: asString(m["model_tier"]),
		}
		if spec.ID == "" {
			spec.ID = spec.Role
		}
		if spec.Role == "" {
			spec.Role = spec.ID
		}
		if spec.ID == "" {
			continue
		}
		out = append(out, spec)
	}
	return out
}

func mergeSpecialists(base, extra []model.SpecialistTemplate) []model.SpecialistTemplate {
	seen := map[string]bool{}
	var out []model.SpecialistTemplate
	for _, spec := range append(append([]model.SpecialistTemplate{}, base...), extra...) {
		id := first(spec.ID, spec.Role)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, spec)
	}
	return out
}

func (r *Runner) runSpecialist(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, spec model.SpecialistTemplate, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) model.SpecialistRun {
	started := r.host.Clock().NowISO()
	run := model.SpecialistRun{
		ID: ids.New("spr"), Agent: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Prompt: spec.Prompt, Tools: append([]string{}, spec.Tools...),
		ModelTier: first(spec.ModelTier, "worker"), Status: "completed", StartedAt: started,
	}
	if _, _, _, exhausted, reason, _ := budget.snapshot(); exhausted && !budget.canSpawnSafe() {
		run.Status = "budget_exhausted"
		run.Detail = reason
		run.FinishedAt = r.host.Clock().NowISO()
		return run
	}
	worker := r.host.ProviderFor(first(spec.ModelTier, "worker"))
	if worker.Name() == "offline" || (len(d.OfflineRules) > 0 && worker.Name() == "offline") {
		answer, reasons := r.OfflineSpecialistAnswer(d, spec, facts, lessons)
		run.Answer = answer
		run.Reasons = reasons
		run.Turns = 1
		run.Usage = model.TokenUsage{TotalTokens: 8, Calls: 1}
		run.Cost = r.host.UsageCostFor(d, providers.Usage{TotalTokens: 8}, 0, worker)
		budget.addUsage(providers.Usage{TotalTokens: 8}, run.Cost)
		run.FinishedAt = r.host.Clock().NowISO()
		r.host.Event("specialist_run", map[string]any{"case_id": c.ID, "role": run.Role, "status": run.Status, "offline": true})
		return run
	}
	tools, _ := r.host.DomainTools(d)
	// An agent the steward or a coordinator made searches only when it was given
	// the tool by name.
	mayWeb := (spec.CreatedBy != "steward" && spec.CreatedBy != "coordinator") || contains(spec.Tools, toolWebSearch)
	if mayWeb && !r.host.AsOfActive(call.context()) {
		tools = append(tools, r.host.WebSearchTools(d)...)
	}
	scoped := append(filterSpecialistTools(tools, spec.Tools), r.host.NamedForecastTools(d, spec.Tools)...)
	scoped = append(scoped, r.host.NamedInvestigationTools(d, spec.Tools)...)
	scoped = slices.DeleteFunc(scoped, func(tool RegisteredTool) bool { return !spec.MayUse(tool.Name) })
	specialistReq := req
	specialistReq.Purpose = "specialist"
	boardCtx := r.readBoard(call.context(), c, spec)
	specialistReq.Instructions = redact.Text(req.Instructions + "\n" + scopedBrief(spec))
	if boardCtx != "" {
		specialistReq.Instructions += "\nRelevant case board:\n" + boardCtx
	}
	specialistReq.Tools = ToolDefs(scoped)
	if spec.Reports == model.ReportsFinding {
		specialistReq = findingRequest(specialistReq, spec)
		if d.SwarmPolicy.MaxReplies > 0 && len(d.Specialists) > 1 {
			specialistReq.JSONSchema = withQuestions(specialistReq.JSONSchema)
		}
	}
	var usage model.TokenUsage
	turns, maxTurns := 0, spec.Limits.Turns(policy.MaxTurnsPerSpecialist)
	begun, used := time.Now(), budget.usedBy(run.Agent)
	charge := func(spent providers.Usage, provider providers.Provider) {
		price := r.host.UsageCostFor(d, spent, 0, provider)
		usage = addProviderUsage(usage, spent)
		used.tokens += max(spent.TotalTokens, spent.PromptTokens+spent.CompletionTokens)
		used.cost += price
		budget.addUsage(spent, price)
	}
	ownLimit := func() string {
		return spec.Limits.Reached(used.tokens, used.cost, used.seconds+time.Since(begun).Seconds())
	}
	defer func() {
		used.seconds += time.Since(begun).Seconds()
		budget.setUsedBy(run.Agent, used)
	}()
	var traces []model.ToolTrace
	var parsed map[string]any // stays nil until the agent replies without tool calls
	for turns < maxTurns {
		if reached := ownLimit(); reached != "" {
			run.Status, run.Detail = "budget_exhausted", reached
			break
		}
		if _, _, _, exhausted, reason, _ := budget.snapshot(); exhausted || budget.hitWall() {
			budget.mu.Lock()
			budget.exhausted = true
			if budget.reason == "" {
				budget.reason = "max_wall_time"
			}
			reason = budget.reason
			budget.mu.Unlock()
			run.Status = "budget_exhausted"
			run.Detail = first(reason, "max_wall_time")
			break
		}
		turns++
		if turns == maxTurns && len(traces) > 0 {
			// The last turn is for the report. Without it an agent can spend every
			// turn on tools and hand the team nothing.
			specialistReq.Tools = nil
			specialistReq.Messages = append(specialistReq.Messages, providers.Message{Role: "user", Content: "This is your last turn. Do not call tools. Report now from the results you have, in the JSON format you were asked for."})
		}
		turnCtx, endTurn := specialistTurn(call.context(), run.Role, turns)
		resp, err := worker.Complete(turnCtx, specialistReq)
		r.host.RecordModelCall(d.ID, "specialist", worker, resp)
		charge(resp.Usage, worker)
		if err != nil || resp.Failed {
			run.Status = "failed"
			run.Detail = first(resp.FailureReason, "specialist model failed")
			endTurn("model_failed")
			break
		}
		if len(resp.ToolCalls) == 0 {
			parsed = resp.Parsed
			if parsed == nil {
				parsed = providers.ExtractJSONObject(resp.Text)
			}
			if !reported(spec, parsed) && ownLimit() == "" {
				var asked providers.Usage
				parsed, asked = r.AskForReport(turnCtx, d, worker, specialistReq, budget)
				usage = addProviderUsage(usage, asked)
				used.tokens, used.cost = used.tokens+asked.TotalTokens, used.cost+r.host.UsageCostFor(d, asked, 0, worker)
			}
			if !reported(spec, parsed) {
				run.Status, run.Detail = "failed", "the agent left no report"
				if truncatedAnswer(resp) {
					run.Detail = "the agent's reply was cut off before it reported"
				}
				endTurn("no_report")
			} else {
				endTurn("report")
			}
			break
		}
		for _, toolCall := range resp.ToolCalls {
			trace := r.ExecuteToolCall(turnCtx, c, d, scoped, toolCall, turns, r.ApplicableLessonsFrom(c, d, facts), nil)
			r.refuseDeferred(c, &trace)
			traces = append(traces, trace)
			if trace.Usage != nil {
				charge(toProviderUsage(*trace.Usage), r.host.WorkerProvider())
			}
		}
		endTurn("tool_calls")
		specialistReq.Messages = append(specialistReq.Messages, providers.Message{Role: "assistant", Content: resp.Text, ToolCalls: resp.ToolCalls})
		for _, trace := range traces[len(traces)-len(resp.ToolCalls):] {
			specialistReq.Messages = append(specialistReq.Messages, providers.Message{Role: "tool", Name: trace.ToolName, ToolCallID: trace.ToolCallID, Content: ToolResultText(promptResult(trace))})
		}
	}
	if turns >= maxTurns && parsed == nil && run.Status == "completed" {
		run.Status = "budget_exhausted"
		run.Detail = "max_turns_per_specialist"
	}
	if parsed != nil {
		run.Answer = parsed["answer"]
		if spec.Reports == model.ReportsFinding {
			run.Answer = nil
			run.Finding = asString(parsed["finding"])
			run.Asks = questionsFrom(first(spec.ID, spec.Role), parsed)
		}
		run.Reasons = stringSlice(parsed["reasons"])
	}
	run.Usage = usage
	run.Cost = r.host.UsageCostFor(d, toProviderUsage(usage), 0, worker)
	run.Turns = turns
	run.ToolTraces = traces
	run.FinishedAt = r.host.Clock().NowISO()
	r.host.Event("specialist_run", map[string]any{"case_id": c.ID, "role": run.Role, "status": run.Status, "turns": turns})
	return run
}

func reported(spec model.SpecialistTemplate, parsed map[string]any) bool {
	if spec.Reports == model.ReportsFinding {
		return strings.TrimSpace(asString(parsed["finding"])) != ""
	}
	return parsed != nil
}

// askForReport asks an agent that left no report once more. A model that spent
// its whole reply reasoning does so again when asked the same way, so this asks
// for the report without the reasoning.
func (r *Runner) AskForReport(ctx context.Context, d model.Domain, worker providers.Provider, req providers.Request, budget *SpecialistBudget) (map[string]any, providers.Usage) {
	ask := "Your last reply ended without a report. Send the complete report now, as short as it can be, in the JSON format you were asked for."
	req.Tools, req.SkipTruncationRetry = nil, true
	req.MaxTokens = max(req.MaxTokens, providers.ReasoningMaxTokens)
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + ask)
	if len(req.Messages) > 0 {
		req.Messages = append(append([]providers.Message{}, req.Messages...), providers.Message{Role: "user", Content: ask})
	}
	var used providers.Usage
	for _, effort := range []string{"none", "low"} {
		if _, _, _, exhausted, _, _ := budget.snapshot(); exhausted || budget.hitWall() || ctx.Err() != nil {
			break
		}
		req.ReasoningEffort = effort
		resp, err := worker.Complete(ctx, req)
		r.host.RecordModelCall(d.ID, "specialist", worker, resp)
		budget.addUsage(resp.Usage, r.host.UsageCostFor(d, resp.Usage, 0, worker))
		used = providers.AddUsage(used, resp.Usage)
		// Some models refuse to turn their reasoning off.
		if err != nil || resp.Failed {
			continue
		}
		if resp.Parsed != nil {
			return resp.Parsed, used
		}
		return providers.ExtractJSONObject(resp.Text), used
	}
	return nil, used
}

// toolResultText gives the model JSON, not Go's print format.
// promptResult is a tool result as a prompt shows it: fenced when it came from
// an outside tool.
func promptResult(trace model.ToolTrace) any {
	if !trace.Untrusted {
		return trace.Result
	}
	return untrusted.Fence(ToolResultText(trace.Result))
}

func ToolResultText(result any) string {
	if text, ok := result.(string); ok {
		return text
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return fmt.Sprint(result)
	}
	return string(raw)
}

// findingRequest swaps the case's answer contract for a single finding.
func findingRequest(req providers.Request, spec model.SpecialistTemplate) providers.Request {
	req.Purpose = providers.PurposeFinding
	req.AllowedAnswers, req.AnswerFields = nil, nil
	text := map[string]any{"type": "string"}
	req.JSONSchemaName = "agent_factory_finding"
	req.JSONSchema = map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"finding", "reasons"},
		"properties": map[string]any{"finding": text, "reasons": map[string]any{"type": "array", "items": text}},
	}
	if len(req.Messages) > 0 {
		brief := providers.FindingPrompt + " Your brief: " + first(spec.Role, spec.ID) + ". " + spec.Prompt
		req.Messages = append(append([]providers.Message{}, req.Messages...), providers.Message{Role: "user", Content: redact.Text(brief)})
	}
	return req
}

func (r *Runner) ApplicableLessonsFrom(c model.Case, d model.Domain, facts []model.Evidence) []model.Lesson {
	cfg, err := r.host.GetConfig(first(c.ConfigurationID, d.CurrentConfigurationID))
	if err != nil {
		return nil
	}
	return r.host.ApplicableLessons(r.live(c.ID), cfg, c.ID, facts)
}

func (r *Runner) OfflineSpecialistAnswer(d model.Domain, spec model.SpecialistTemplate, facts []model.Evidence, lessons []string) (any, []string) {
	if spec.OfflineAnswer != nil {
		return spec.OfflineAnswer, []string{"specialist offline answer"}
	}
	rules := spec.OfflineRules
	if len(rules) == 0 {
		rules = d.OfflineRules
	}
	if domainHasFields(d) {
		values, _, reasons := r.host.ApplyOfflineFieldRules(d, facts, lessons, nil)
		return values, stringSlice(reasons)
	}
	answer, reasons := r.host.ApplyOfflineRules(rules, facts, lessons, d.AllowedAnswers)
	return answer, stringSlice(reasons)
}

func (r *Runner) synthesizeSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, outputs []model.SpecialistRun, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) (map[string]any, providers.Usage, error) {
	usable := []model.SpecialistRun{}
	for _, run := range outputs {
		if (run.Answer != nil || run.Finding != "") && run.Status == "completed" {
			usable = append(usable, run)
		}
	}
	if merged, mergeErr := mergeOwnedAnswers(usable, d.Specialists); mergeErr != nil {
		_, _ = r.AppendBoard(c, d, "coordinator", "coordinator", model.BoardKindChallenge, "ownership conflict: "+mergeErr.Error(), nil, nil, model.TokenUsage{}, call.DryRun)
		return nil, providers.Usage{}, r.host.Refuse("Propose", "ownership conflict: "+mergeErr.Error())
	} else if merged != nil {
		budget.addUsage(localWork, 0)
		parsed := map[string]any{"answer": unwrapOwnedAnswer(merged, domainHasFields(d)), "reasons": []any{"disjoint specialist merge"}, "doubt": 0.2, "cited_evidence": []any{}}
		if domainHasFields(d) {
			fields := []any{}
			for name, value := range merged {
				fields = append(fields, map[string]any{"name": name, "value": value, "reason": "owned specialist field", "cited_evidence": []any{}})
			}
			parsed["fields"] = fields
		}
		return parsed, providers.Usage{TotalTokens: 4}, nil
	}
	if len(usable) == 0 {
		return nil, providers.Usage{}, nil
	}
	cited := []any{}
	if policy.Synthesize == "majority" || r.host.ProviderFor("worker").Name() == "offline" {
		answer := majorityAnswer(usable)
		if policy.Synthesize == "coordinator" && r.host.ProviderFor("worker").Name() == "offline" {
			if domainHasFields(d) {
				values, fields, reasons := r.host.ApplyOfflineFieldRules(d, facts, lessons, c.Input)
				budget.addUsage(localWork, 0)
				return map[string]any{"answer": values, "fields": r.host.FieldAnswerDocs(fields), "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}, providers.Usage{TotalTokens: 4}, nil
			}
			if answer == nil {
				offline, reasons := r.host.ApplyOfflineRules(d.OfflineRules, facts, lessons, d.AllowedAnswers)
				answer = offline
				budget.addUsage(localWork, 0)
				return map[string]any{"answer": answer, "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}, providers.Usage{TotalTokens: 4}, nil
			}
		}
		reasons := []any{"specialist synthesis"}
		parsed := map[string]any{"answer": answer, "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
		budget.addUsage(localWork, 0)
		if domainHasFields(d) {
			if m, ok := asStructuredMap(answer); ok {
				parsed["answer"] = m
				fields := []any{}
				for name, value := range m {
					fields = append(fields, map[string]any{"name": name, "value": value, "reason": "specialist synthesis", "cited_evidence": cited})
				}
				parsed["fields"] = fields
			}
		}
		return parsed, providers.Usage{TotalTokens: 4}, nil
	}
	if _, _, _, exhausted, reason, _ := budget.snapshot(); exhausted && reason != "" && len(usable) == 0 {
		return nil, providers.Usage{}, nil
	}
	synthReq := req
	synthReq.Purpose = "synthesize"
	docs := make([]map[string]any, 0, len(usable))
	for _, run := range usable {
		doc := map[string]any{"role": run.Role, "reasons": run.Reasons}
		if run.Finding != "" {
			doc["finding"] = run.Finding
		} else {
			doc["answer"] = run.Answer
		}
		docs = append(docs, doc)
	}
	synthReq.Instructions = redact.Text(req.Instructions + "\nSynthesize the specialist outputs into one final proposal. Specialist outputs: " + fmt.Sprint(docs))
	worker := r.host.ProviderFor("worker")
	resp, err := worker.Complete(call.context(), synthReq)
	r.host.RecordModelCall(d.ID, "synthesizer", worker, resp)
	budget.addUsage(resp.Usage, r.host.UsageCostFor(d, resp.Usage, 0, worker))
	if err != nil {
		return nil, resp.Usage, err
	}
	if resp.Parsed == nil {
		resp.Parsed = providers.ExtractJSONObject(resp.Text)
	}
	if resp.Failed || resp.Parsed == nil || resp.Parsed["answer"] == nil {
		answer := majorityAnswer(usable)
		if answer == nil {
			return nil, resp.Usage, nil
		}
		return map[string]any{"answer": answer, "reasons": []any{"specialist majority fallback"}, "doubt": 0.3, "cited_evidence": cited}, resp.Usage, nil
	}
	if resp.Parsed["reasons"] == nil {
		resp.Parsed["reasons"] = []any{"specialist synthesis"}
	}
	return resp.Parsed, resp.Usage, nil
}

func RunContribution(run model.SpecialistRun) any {
	if run.Finding != "" {
		return run.Finding
	}
	return run.Answer
}

func majorityAnswer(runs []model.SpecialistRun) any {
	counts := map[string]int{}
	values := map[string]any{}
	best, bestN := "", 0
	for _, run := range runs {
		if run.Answer == nil {
			continue
		}
		key := fmt.Sprint(run.Answer)
		counts[key]++
		values[key] = run.Answer
		if counts[key] > bestN {
			best, bestN = key, counts[key]
		}
	}
	return values[best]
}

func filterSpecialistTools(tools []RegisteredTool, allowed []string) []RegisteredTool {
	var out []RegisteredTool
	for _, tool := range tools {
		if !tool.ReadOnly {
			continue
		}
		if len(allowed) > 0 && !contains(allowed, tool.Name) {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func (r *Runner) ListSpecialistTraces(caseID, domainID string) ([]model.SpecialistTrace, error) {
	rows, err := r.host.ListKind("specialist_trace")
	if err != nil {
		return nil, err
	}
	out := make([]model.SpecialistTrace, 0, len(rows))
	for _, raw := range rows {
		tr, err := decode[model.SpecialistTrace](raw)
		if err != nil {
			return nil, err
		}
		if caseID != "" && tr.CaseID != caseID {
			continue
		}
		if domainID != "" && tr.DomainID != domainID {
			continue
		}
		out = append(out, tr)
	}
	return out, nil
}

func (r *Runner) EvaluateBaselineGate(domainID, actorID string, heldOut []string) (model.BaselineGate, error) {
	if _, err := r.host.RequirePolicyActor(actorID, "BaselineGate"); err != nil {
		return model.BaselineGate{}, err
	}
	d, err := r.host.GetDomain(domainID)
	if err != nil {
		return model.BaselineGate{}, err
	}
	wanted := map[string]bool{}
	for _, id := range heldOut {
		if id != "" {
			wanted[id] = true
		}
	}
	cfg, err := r.host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return model.BaselineGate{}, err
	}
	policy := casePolicy(d)
	cases, _ := r.host.ListKind("case")
	var reports []map[string]any
	var singleScores, teamScores []float64
	var singleCost, teamCost, singleLat, teamLat float64
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != domainID || c.SnapshotID == "" {
			continue
		}
		if len(wanted) > 0 && !wanted[c.ID] {
			continue
		}
		truth, ok := r.host.GroundTruth(c, AssessOptions{IncludeProposed: false})
		if !ok {
			continue
		}
		facts, _ := r.host.SnapshotFacts(r.live(c.ID), c.SnapshotID)
		lessons := r.host.ActiveLessonStatements(r.live(c.ID), cfg, c.ID, facts)
		req := providers.Request{
			Instructions: withRules(cfg.Instructions, r.host.ApplicableLessons(r.live(c.ID), cfg, c.ID, facts)), Snapshot: map[string]any{"facts": factDocs(facts), "input": c.Input},
			Lessons: lessons, AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
			AnswerFields: answerFieldDocs(d),
		}
		start := time.Now()
		singleResp, err := r.host.Complete(d, req, facts, lessons)
		singleLat += float64(time.Since(start).Milliseconds())
		if err != nil || singleResp.Parsed == nil {
			continue
		}
		singleAnswer := singleResp.Parsed["answer"]
		singleCost += r.host.UsageCostFor(d, singleResp.Usage, d.UnitCosts["propose"], r.host.ProviderFor("worker"))
		teamDomain := d
		teamDomain.TeamMode = model.TeamSpecialists
		// The web may show how a past case ended.
		teamDomain.WebSearch.Enabled = false
		start = time.Now()
		teamResp, err := r.ProposeWithSpecialistsCall(c, teamDomain, req, facts, lessons, SpecialistCall{DryRun: true})
		teamLat += float64(time.Since(start).Milliseconds())
		if err != nil || teamResp.Parsed == nil {
			continue
		}
		teamAnswer := teamResp.Parsed["answer"]
		teamCost += r.host.UsageCostFor(d, teamResp.Usage, d.UnitCosts["propose"], r.host.ProviderFor("worker"))
		ss := r.host.ScoreAgainstTruth(d, singleAnswer, truth)
		ts := r.host.ScoreAgainstTruth(d, teamAnswer, truth)
		singleScores = append(singleScores, ss)
		teamScores = append(teamScores, ts)
		reports = append(reports, CanonicalReport(map[string]any{
			"case_id": c.ID, "truth": truth, "single_answer": singleAnswer, "specialist_answer": teamAnswer,
			"single_score": ss, "specialist_score": ts,
		}))
	}
	gate := model.BaselineGate{
		DomainID: domainID, CaseCount: len(reports), Cases: reports, EvaluatedAt: r.host.Clock().NowISO(),
		SingleCost: singleCost, SpecialistCost: teamCost, SingleLatencyMS: singleLat, SpecialistLatencyMS: teamLat,
		Fingerprint: d.DomainVersion,
	}
	if len(singleScores) > 0 {
		gate.SingleAccuracy = mean(singleScores)
		gate.SpecialistAccuracy = mean(teamScores)
		gate.AccuracyDelta = gate.SpecialistAccuracy - gate.SingleAccuracy
	}
	switch {
	case gate.CaseCount < policy.MinHeldOutCases:
		gate.Status = model.GateInconclusive
	case gate.AccuracyDelta > policy.MinAccuracyDelta:
		gate.Status = model.GatePassed
	default:
		gate.Status = model.GateFailed
	}
	d.BaselineGate = &gate
	if err := r.host.Save("domain", d.ID, d); err != nil {
		return model.BaselineGate{}, err
	}
	if err := r.host.Save("baseline_gate", domainID, gate); err != nil {
		return model.BaselineGate{}, err
	}
	r.host.Event("baseline_gate", map[string]any{"domain_id": domainID, "status": gate.Status, "delta": gate.AccuracyDelta, "cases": gate.CaseCount})
	return gate, nil
}

func (r *Runner) PromoteSpecialists(domainID, actorID, overrideReason string, force bool) (model.Domain, error) {
	person, err := r.host.RequirePolicyActor(actorID, "PromoteSpecialists")
	if err != nil {
		return model.Domain{}, err
	}
	d, err := r.host.GetDomain(domainID)
	if err != nil {
		return model.Domain{}, err
	}
	if d.BaselineGate == nil || d.BaselineGate.Status != model.GatePassed {
		if !force || strings.TrimSpace(overrideReason) == "" {
			return model.Domain{}, r.host.Refuse("PromoteSpecialists", "specialist-team mode needs a passing single-agent baseline gate or an owner override with a reason")
		}
		if !contains(person.Authorities, "owner") {
			return model.Domain{}, r.host.Refuse("PromoteSpecialists", "only an owner can override the baseline gate")
		}
		gate := model.BaselineGate{Status: model.GateOverridden, DomainID: domainID, OverrideReason: overrideReason, OverriddenBy: actorID, EvaluatedAt: r.host.Clock().NowISO()}
		if d.BaselineGate != nil {
			gate = *d.BaselineGate
			gate.Status = model.GateOverridden
			gate.OverrideReason = overrideReason
			gate.OverriddenBy = actorID
		}
		d.BaselineGate = &gate
		d.TeamOverrideReason = overrideReason
		d.TeamOverriddenBy = actorID
		r.host.Event("baseline_gate_override", map[string]any{"domain_id": domainID, "actor_id": actorID, "reason": overrideReason})
	}
	d.TeamMode = model.TeamSpecialists
	d.RequestedTeamMode = model.TeamSpecialists
	if err := r.host.Save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	r.host.Event("team_mode", map[string]any{"domain_id": domainID, "team_mode": d.TeamMode, "actor_id": actorID})
	return d, nil
}

func (r *Runner) DisableSpecialists(domainID, actorID string) (model.Domain, error) {
	if _, err := r.host.RequirePolicyActor(actorID, "DisableSpecialists"); err != nil {
		return model.Domain{}, err
	}
	d, err := r.host.GetDomain(domainID)
	if err != nil {
		return model.Domain{}, err
	}
	d.TeamMode = model.TeamSingle
	d.RequestedTeamMode = model.TeamSingle
	if err := r.host.Save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	r.host.Event("team_mode", map[string]any{"domain_id": domainID, "team_mode": d.TeamMode, "actor_id": actorID})
	return d, nil
}

func CanonicalReport(row map[string]any) map[string]any {
	raw, err := canonical.JSON(row)
	if err != nil {
		return row
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return row
	}
	return out
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}
