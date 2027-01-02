package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Purposes of the calls in a debate.
const (
	PurposeDebateCritic    = "discovery_debate_critic"
	PurposeDebateFalsifier = "discovery_debate_falsifier"
	PurposeDebateVerdict   = "discovery_debate_verdict"
	PurposeDebateArbiter   = "discovery_debate_arbiter"
)

// What the arbiter can tell the next round to do.
const (
	DirectionKeepLead = "keep_lead"
	DirectionWiden    = "widen_search"
)

const (
	debateBatch           = 8
	debateChecksEach      = 2
	debateIdeasPerRound   = 4
	debateAnswerTokens    = 8192
	debateMinHoldBack     = 0.15
	debateMaxHoldBack     = 0.5
	debateCallsToHoldBack = 4
)

// Reviewers are the models that question what the explorers found.
type Reviewers struct {
	Critic    providers.Provider
	Falsifier providers.Provider
	Arbiter   providers.Provider
}

// PickReviewers checks that four different models do the four jobs. A model that
// judges its own answer, or a team of one model, agrees with itself. The second
// result says what is wrong, and is empty when the debate can run.
func PickReviewers(worker, steward, judge, arbiter providers.Provider) (Reviewers, string) {
	jobs := []struct {
		role     string
		provider providers.Provider
	}{{"worker", worker}, {"steward", steward}, {"judge", judge}, {"arbiter", arbiter}}
	seen := map[string]string{}
	for _, job := range jobs {
		if job.provider == nil || job.provider.Name() == "offline" || job.provider.Name() == "invalid" {
			return Reviewers{}, "the " + job.role + " has no model"
		}
		id := modelIdentity(job.provider)
		if other, taken := seen[id]; taken {
			return Reviewers{}, "the " + job.role + " and the " + other + " use the same model"
		}
		seen[id] = job.role
	}
	return Reviewers{Critic: steward, Falsifier: judge, Arbiter: arbiter}, ""
}

// modelIdentity ignores the gateway prefix, because "openai/x" and "x" are one model.
func modelIdentity(p providers.Provider) string {
	id := strings.ToLower(strings.TrimSpace(providers.ModelOf(p)))
	return id[strings.LastIndex(id, "/")+1:]
}

// HoldBackShare is the part of a run's caps that the debate needs at the end.
func (r Reviewers) HoldBackShare(budget *Budget, promptTokens int) float64 {
	if promptTokens <= 0 {
		promptTokens = DefaultPromptTokens
	}
	share := debateMinHoldBack
	if limit := budget.MaxTokens(); limit > 0 {
		share = math.Max(share, float64(debateCallsToHoldBack*(promptTokens/3+debateAnswerTokens))/float64(limit))
	}
	if limit := budget.MaxCost(); limit > 0 {
		cost := 0.0
		for _, p := range []providers.Provider{r.Critic, r.Falsifier, r.Falsifier, r.Arbiter} {
			cost += WorstCaseCost(providers.ModelOf(p), promptTokens/3, debateAnswerTokens, budgetUnitCosts(budget))
		}
		share = math.Max(share, cost/limit)
	}
	return math.Min(share, debateMaxHoldBack)
}

// DebateInput is what one debate works on.
type DebateInput struct {
	Domain    model.Domain
	Request   Request
	Reviewers Reviewers
	// Records are the rows the explorers searched. The later rows never come here.
	Records []map[string]any
	Tree    *HypothesisTree
	// Findings are the candidates, by their id in the tree.
	Findings map[string]Pattern
	Round    int
	// Stalled says why the search stopped getting better. It is empty while it does.
	Stalled string
	// NoCritic skips the critic's call.
	NoCritic bool
}

// DebateCall is one model call, for the run's transcript.
type DebateCall struct {
	Role         string           `json:"role"`
	Model        string           `json:"model"`
	Round        int              `json:"round"`
	Ideas        []string         `json:"ideas,omitempty"`
	PromptTokens int              `json:"prompt_tokens"`
	Checks       []map[string]any `json:"checks,omitempty"`
	Answer       map[string]any   `json:"answer,omitempty"`
	Error        string           `json:"error,omitempty"`
}

// DebateResult is what one debate led to. The verdicts are in the tree.
type DebateResult struct {
	Direction       string
	DirectionReason string
	// Joined are findings the engine could test for a joined idea, by its id.
	Joined map[string]Pattern
	// Compared counts the comparisons those tests made.
	Compared int
	Calls    []DebateCall
}

type debate struct {
	loop   *Loop
	in     DebateInput
	result DebateResult
	tables []map[string]any
}

// Debate lets three models question the findings that are waiting for a ruling. The
// critic looks for weak points and for findings that belong together. The falsifier
// tries to disprove each one with queries of its own. The arbiter promotes, rejects,
// or holds what is left. A finding without a ruling is not promoted, so an error
// leaves it waiting.
func (l *Loop) Debate(ctx context.Context, in DebateInput) (result DebateResult, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := &debate{loop: l, in: in, result: DebateResult{Joined: map[string]Pattern{}}}
	waiting := d.waiting()
	if len(waiting) == 0 && in.Stalled == "" {
		return d.result, nil
	}
	ctx, span := obs.Start(ctx, "discovery.debate", obs.WithAttrs("agent_factory.round", in.Round, "agent_factory.findings.count", len(waiting)))
	defer func() { traceDebate(span, in, result, err) }()
	errs := []error{}
	if !in.NoCritic {
		if err := d.criticize(ctx, waiting); err != nil {
			errs = append(errs, fmt.Errorf("critic: %w", err))
		}
		// The critic may have joined findings. Those need a ruling too.
		waiting = d.waiting()
	}
	for start := 0; start < len(waiting); start += debateBatch {
		batch := waiting[start:min(start+debateBatch, len(waiting))]
		if err := d.falsify(ctx, batch); err != nil {
			errs = append(errs, fmt.Errorf("falsifier: %w", err))
			if stopDebate(ctx, err) {
				return d.result, errors.Join(errs...)
			}
			continue
		}
		left := []string{}
		for _, id := range batch {
			if node, _ := in.Tree.Node(id); node.State == model.HypothesisNodeTested {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			continue
		}
		if err := d.arbitrate(ctx, left); err != nil {
			errs = append(errs, fmt.Errorf("arbiter: %w", err))
			if stopDebate(ctx, err) {
				return d.result, errors.Join(errs...)
			}
		}
	}
	if in.Stalled != "" && d.result.Direction == "" {
		if err := d.arbitrate(ctx, nil); err != nil {
			errs = append(errs, fmt.Errorf("arbiter: %w", err))
		}
	}
	return d.result, errors.Join(errs...)
}

func stopDebate(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, ErrBudgetExhausted)
}

// waiting lists the findings that passed the engine's checks and have no ruling. One
// that is on hold gets a second look in a later round, so that the falsifier can check
// what the arbiter asked for.
func (d *debate) waiting() []string {
	out := []string{}
	for _, node := range d.in.Tree.Nodes {
		if node.State != model.HypothesisNodeTested || node.Ruling != "" && !d.secondLook(node) {
			continue
		}
		if _, known := d.in.Findings[node.ID]; known || node.Joined {
			out = append(out, node.ID)
		}
	}
	return out
}

func (d *debate) secondLook(node model.HypothesisNode) bool {
	rulings, last := 0, 0
	for _, item := range node.Evidence {
		if item.Kind == "ruling" {
			rulings, last = rulings+1, item.Round
		}
	}
	return node.Ruling == model.RulingHold && rulings == 1 && last < d.in.Round
}

func (d *debate) criticize(ctx context.Context, waiting []string) error {
	batches := [][]string{}
	for start := 0; start < len(waiting); start += debateBatch {
		batches = append(batches, waiting[start:min(start+debateBatch, len(waiting))])
	}
	if len(batches) == 0 {
		batches = append(batches, nil)
	}
	for _, batch := range batches {
		answer, err := d.ask(ctx, d.in.Reviewers.Critic, PurposeDebateCritic, ActorCritic, debateCriticPrompt, batch, nil)
		if err != nil {
			return err
		}
		critic := providers.ModelOf(d.in.Reviewers.Critic)
		for _, row := range findingsFromAny(answer["challenges"]) {
			id, reason := asString(row["id"]), asString(row["reason"])
			if reason == "" || !contains(batch, id) {
				continue
			}
			d.in.Tree.Challenge(id, model.HypothesisEvidence{Kind: "challenge", Round: d.in.Round, Actor: ActorCritic, Model: critic, Reason: reason})
		}
		for _, row := range findingsFromAny(answer["joins"]) {
			d.join(ctx, stringSlice(row["ids"]), asString(row["statement"]))
		}
		added := 0
		for _, row := range findingsFromAny(answer["ideas"]) {
			if added == debateIdeasPerRound {
				break
			}
			parent := asString(row["parent"])
			if _, known := d.in.Tree.Node(parent); !known {
				parent = ""
			}
			if _, fresh := d.in.Tree.Propose(asString(row["statement"]), asString(row["mechanism"]), asString(row["measure"]), nestedPlanMap(row["slice"]), ActorCritic, parent, d.in.Round); fresh {
				added++
			}
		}
	}
	return nil
}

// join puts findings under one idea. When they share part of their slice, the engine
// tests that part on all the rows.
func (d *debate) join(ctx context.Context, ids []string, statement string) {
	before := len(d.in.Tree.Nodes)
	id, err := d.in.Tree.Join(ids, statement, ActorCritic, d.in.Round)
	if err != nil {
		d.loop.event("discovery_join_refused", map[string]any{"ideas": ids, "reason": err.Error()})
		return
	}
	node, _ := d.in.Tree.Node(id)
	if len(d.in.Tree.Nodes) == before || len(node.Slice) == 0 {
		return
	}
	for _, child := range node.ChildIDs {
		member, ok := d.in.Findings[child]
		if !ok {
			continue
		}
		hit, compared, reasons := d.loop.testShared(ctx, d.in, member, node.Slice, node.Statement)
		d.result.Compared += compared
		if hit == nil {
			// The findings can still belong together when what they share does not
			// stand out on its own.
			d.in.Tree.Challenge(id, model.HypothesisEvidence{Kind: "check", Round: d.in.Round, Actor: ActorEngine, Reason: "the shared slice alone did not pass: " + first(strings.Join(reasons, "; "), "no difference")})
			return
		}
		d.result.Joined[id] = *hit
		d.in.Tree.Challenge(id, model.HypothesisEvidence{Kind: "check", Round: d.in.Round, Actor: ActorEngine, Reason: fmt.Sprintf("the shared slice passed on all rows (p=%.3g)", hit.PValue)})
		return
	}
}

// testShared puts the shared slice of a joined idea through the same checks as any
// other finding.
func (l *Loop) testShared(ctx context.Context, in DebateInput, member Pattern, slice map[string]any, statement string) (*Pattern, int, []string) {
	hit := Pattern{
		Mechanism: member.Mechanism, Measure: member.Measure, Slice: slice, Basis: member.Basis, Statement: statement,
		QueryKind: discoveryKindClaim, SliceKeys: member.SliceKeys, SQLSchema: member.SQLSchema,
	}
	if err := l.readyClaim(ctx, &hit, in.Domain, in.Request, in.Records); err != nil {
		return nil, 0, []string{err.Error()}
	}
	x := &exploration{loop: l, domain: in.Domain, req: in.Request, records: in.Records, family: newTestFamily(), asked: map[string]int{}, coverage: newCoverage(nil)}
	plan := DiscoveryQueryPlan{Measure: member.Measure, SliceKeys: member.SliceKeys, Path: discoveryPathLoop, TimeFields: in.Domain.PatternVocab.TimeFields}
	x.judge(ctx, 1, []Pattern{hit}, plan, turnSpend{})
	if len(x.supported) == 0 {
		reasons := []string{}
		for _, entry := range x.ledger.entries {
			reasons = append(reasons, entry.Reasons...)
		}
		return nil, x.family.total(), reasons
	}
	found := x.supported[0]
	return &found, x.family.total(), nil
}

// debateCheck is one query the falsifier asked for.
type debateCheck struct {
	id, idea, why, query, result, failed string
}

func (c debateCheck) view(limit int) map[string]any {
	out := map[string]any{"id": c.id, "idea": c.idea, "why": clipDiscoveryText(c.why, 200), "query": clipDiscoveryText(c.query, limit)}
	if c.failed != "" {
		out["error"] = clipDiscoveryText(c.failed, 200)
	} else {
		out["result"] = clipDiscoveryText(c.result, limit)
	}
	return out
}

// falsify asks for queries that could disprove each finding, runs them, and asks
// what they show. Only a query that ran can falsify a finding.
func (d *debate) falsify(ctx context.Context, batch []string) error {
	falsifier := providers.ModelOf(d.in.Reviewers.Falsifier)
	answer, err := d.ask(ctx, d.in.Reviewers.Falsifier, PurposeDebateFalsifier, ActorFalsifier, debateFalsifierPrompt, batch, nil)
	if err != nil {
		return err
	}
	checks, perIdea := []debateCheck{}, map[string]int{}
	for _, row := range findingsFromAny(answer["checks"]) {
		idea := asString(row["id"])
		plan := DiscoveryQueryPlan{SQL: asString(row["sql"]), Starlark: asString(row["starlark"])}
		if !contains(batch, idea) || perIdea[idea] == debateChecksEach || !PlanHasQuery(plan) {
			continue
		}
		perIdea[idea]++
		check := debateCheck{id: fmt.Sprintf("C%d", len(checks)+1), idea: idea, why: asString(row["why"])}
		plan.Kind = discoveryPlanKind(plan)
		check.query = DiscoveryPlanQuery(plan)
		raw, _, err := d.loop.queryDiscovery(ctx, plan, d.in.Domain, d.in.Request, d.in.Records)
		if err != nil {
			check.failed = redactDiscoveryError(err)
		} else {
			kept, rows := clipObservation(raw)
			text, _ := json.Marshal(kept)
			check.result = fmt.Sprintf("%d rows: %s", rows, text)
		}
		checks = append(checks, check)
	}
	if len(checks) == 0 {
		for _, id := range batch {
			d.in.Tree.Challenge(id, model.HypothesisEvidence{Kind: "check", Round: d.in.Round, Actor: ActorFalsifier, Model: falsifier, Reason: "the falsifier asked for no check that could run"})
		}
		return nil
	}
	answer, err = d.ask(ctx, d.in.Reviewers.Falsifier, PurposeDebateVerdict, ActorFalsifier, debateVerdictPrompt, batch, checks)
	if err != nil {
		return err
	}
	byID := map[string]debateCheck{}
	for _, check := range checks {
		byID[check.id] = check
		d.in.Tree.Challenge(check.idea, model.HypothesisEvidence{
			Kind: "check", Round: d.in.Round, Actor: ActorFalsifier, Model: falsifier, Reason: check.why, Query: check.query, Result: clipDiscoveryText(check.result, 1000), Error: check.failed,
		})
	}
	for _, row := range findingsFromAny(answer["verdicts"]) {
		id, reason := asString(row["id"]), asString(row["reason"])
		if !contains(batch, id) || reason == "" {
			continue
		}
		item := model.HypothesisEvidence{Round: d.in.Round, Actor: ActorFalsifier, Model: falsifier, Reason: reason}
		if !strings.EqualFold(asString(row["verdict"]), "falsified") {
			item.Kind = "check"
			d.in.Tree.Challenge(id, item)
			continue
		}
		for _, name := range append(stringSlice(row["checks"]), asString(row["check"])) {
			if check, ok := byID[name]; ok && check.failed == "" && check.idea == id {
				item.Query, item.Result = check.query, clipDiscoveryText(check.result, 1000)
				break
			}
		}
		if item.Query == "" {
			// Doubt without evidence goes to the arbiter as an objection.
			item.Kind = "challenge"
			d.in.Tree.Challenge(id, item)
			continue
		}
		d.in.Tree.Falsify(id, item)
	}
	return nil
}

func (d *debate) arbitrate(ctx context.Context, batch []string) error {
	answer, err := d.ask(ctx, d.in.Reviewers.Arbiter, PurposeDebateArbiter, ActorArbiter, debateArbiterPrompt, batch, nil)
	if err != nil {
		return err
	}
	arbiter := providers.ModelOf(d.in.Reviewers.Arbiter)
	for _, row := range findingsFromAny(answer["rulings"]) {
		id, reason, ruling := asString(row["id"]), asString(row["reason"]), strings.ToLower(asString(row["ruling"]))
		if !contains(batch, id) || reason == "" {
			continue
		}
		switch ruling {
		case model.RulingPromote, model.RulingReject, model.RulingHold:
			d.in.Tree.Rule(id, ruling, model.HypothesisEvidence{Round: d.in.Round, Actor: ActorArbiter, Model: arbiter, Reason: reason})
		}
	}
	direction := nestedPlanMap(answer["direction"])
	switch choice := strings.ToLower(asString(direction["choice"])); choice {
	case DirectionKeepLead, DirectionWiden:
		d.result.Direction, d.result.DirectionReason = choice, clipDiscoveryText(asString(direction["reason"]), treeMaxStatement)
	}
	return nil
}

// debateView says how much one prompt carries. Each level sends less than the one
// before it, and every finding of the batch is in all of them.
type debateView struct {
	tree, text, evidence int
}

var debateViews = []debateView{
	{tree: 3000, text: 800, evidence: 24},
	{tree: 1500, text: 400, evidence: 10},
	{tree: 600, text: 200, evidence: 5},
	{tree: 200, text: 100, evidence: 3},
	{tree: 0, text: 60, evidence: 1},
}

func (d *debate) ask(ctx context.Context, provider providers.Provider, purpose, role, instructions string, batch []string, checks []debateCheck) (map[string]any, error) {
	call := DebateCall{Role: role, Model: providers.ModelOf(provider), Round: d.in.Round, Ideas: batch}
	for _, check := range checks {
		call.Checks = append(call.Checks, check.view(2000))
	}
	ctx, span := obs.Start(ctx, "invoke_agent "+role, obs.WithAttrs("gen_ai.operation.name", "invoke_agent", "gen_ai.agent.name", role))
	answer, tokens, err := d.complete(ctx, provider, purpose, instructions, batch, checks)
	span.FailErr(err)
	span.End()
	call.PromptTokens, call.Answer = tokens, answer
	if err != nil {
		call.Error = redactDiscoveryError(err)
	}
	d.result.Calls = append(d.result.Calls, call)
	return answer, err
}

func (d *debate) complete(ctx context.Context, provider providers.Provider, purpose, instructions string, batch []string, checks []debateCheck) (map[string]any, int, error) {
	in := d.in
	limit := in.Request.MaxPromptTokens
	if limit <= 0 {
		limit = DefaultPromptTokens
	}
	limit = max(limit, minPromptTokens)
	if d.tables == nil {
		d.tables = tableViews(profileDiscoveryTables(in.Records, in.Domain.PatternVocab.TimeFields))[0]
	}
	var req providers.Request
	size, fits := 0, false
	for level, view := range debateViews {
		snapshot := map[string]any{
			"question":  clipDiscoveryText(in.Request.Question, 2000),
			"round":     in.Round,
			"findings":  d.views(batch, view),
			"sql_table": "records",
		}
		if view.text > 100 || view.tree > 0 && purpose == PurposeDebateFalsifier {
			snapshot["tables"] = d.tables
		}
		if others := in.Tree.Summary(view.tree, batch...); others != nil {
			snapshot["other_ideas"] = others
		}
		if in.Stalled != "" {
			snapshot["search_stalled"] = in.Stalled
		}
		if len(checks) > 0 {
			rows := []map[string]any{}
			for _, check := range checks {
				rows = append(rows, check.view(view.text*3))
			}
			snapshot["checks"] = rows
		}
		raw := providers.Request{
			Purpose: purpose, Instructions: instructions, Snapshot: snapshot, MaxTokens: debateAnswerTokens, SkipTruncationRetry: true,
			Temperature: in.Request.Temperature, TemperatureSet: in.Request.TemperatureSet || in.Request.Temperature != nil, Seed: in.Request.Seed,
		}
		if level < len(debateViews)-1 && EstimatePromptTokens(raw) > limit {
			// Masking is slow, and a prompt this long is not sent.
			continue
		}
		req = safeDiscoveryRequest(raw)
		if size = EstimatePromptTokens(req); size <= limit {
			fits = true
			break
		}
	}
	if !fits {
		return nil, size, fmt.Errorf("the prompt needs %d tokens and the limit is %d", size, limit)
	}
	resp, err := budgetedComplete(ctx, provider, req, in.Request.Budget)
	if err == nil && truncatedAnswer(resp) {
		req.MaxTokens = providers.EscalateMaxTokens(req.MaxTokens, true)
		resp, err = budgetedComplete(ctx, provider, req, in.Request.Budget)
	}
	if err != nil {
		return nil, size, err
	}
	if truncatedAnswer(resp) {
		return nil, size, errTruncatedAnswer
	}
	answer := resp.Parsed
	if answer == nil {
		answer = nestedPlanMap(resp.Text)
	}
	if answer == nil {
		return nil, size, errors.New("the answer was not JSON")
	}
	return answer, size, nil
}

// measuredByEngine says what was compared, because bare numbers next to the averages in
// a statement look like a contradiction.
func measuredByEngine(hit Pattern) map[string]any {
	out := map[string]any{"p_value": hit.PValue, "difference": hit.Effect}
	switch {
	case hit.LevelShift && hit.Basis != nil && hit.Basis.Past:
		out["points_in_time"] = hit.Support
	case hit.LevelShift:
		out["readings"] = hit.Support
	default:
		out["rows_in_slice"] = hit.Support
	}
	if hit.LevelShift && (hit.BeforeLevel != 0 || hit.AfterLevel != 0) {
		out["before"], out["after"] = hit.BeforeLevel, hit.AfterLevel
	}
	return out
}

// views describes the findings of a batch with the evidence so far.
func (d *debate) views(batch []string, view debateView) []map[string]any {
	out := make([]map[string]any, 0, len(batch))
	for _, id := range batch {
		node, ok := d.in.Tree.Node(id)
		if !ok {
			continue
		}
		row := map[string]any{"id": id, "statement": clipDiscoveryText(node.Statement, max(view.text, 100)), "partitions": clipList(node.Partitions, 6)}
		if len(node.Tables) > 0 {
			row["tables"] = clipList(node.Tables, 6)
		}
		if len(node.Slice) > 0 {
			row["slice"], row["mechanism"], row["measure"] = node.Slice, node.Mechanism, node.Measure
		}
		if node.Joined {
			row["joins"] = node.ChildIDs
		}
		if hit, known := d.in.Findings[id]; known {
			row["engine_measured"] = measuredByEngine(hit)
			if _, query := hit.EvidenceQuery(); query != "" {
				row["query"] = clipDiscoveryText(query, view.text)
			}
			if hit.Basis != nil && hit.Basis.Past {
				row["compared_with"] = "its own past"
			}
		}
		evidence := []map[string]any{}
		for _, item := range node.Evidence[max(0, len(node.Evidence)-view.evidence):] {
			line := map[string]any{"by": item.Actor, "kind": item.Kind, "reason": clipDiscoveryText(item.Reason, view.text)}
			if item.Query != "" {
				line["query"], line["result"] = clipDiscoveryText(item.Query, view.text), clipDiscoveryText(first(item.Error, item.Result), view.text)
			}
			evidence = append(evidence, line)
		}
		if len(evidence) > 0 {
			row["evidence"] = evidence
		}
		out = append(out, row)
	}
	return out
}

func clipList(in []string, limit int) []string {
	return in[:min(limit, len(in))]
}

func contains(in []string, v string) bool {
	for _, item := range in {
		if item == v {
			return true
		}
	}
	return false
}

const debateCriticPrompt = `You are the critic in a team that looks for real problems in a dataset. Other agents each searched one part of the data. "findings" are what they found, with the numbers the engine measured. "engine_measured" is the engine's own test. It can average each point in time first and pick the break point itself, so a small gap to the averages or counts in the statement is no objection. "other_ideas" are earlier ideas and where they stand.
Return JSON with these keys. Use empty lists when there is nothing to say.
- "challenges": weak points, as [{"id", "reason"}]. Name a specific other explanation, a wrong comparison, a wrong name for what happened, or a contradiction with another finding. General doubt is no challenge.
- "joins": findings from different partitions or tables that have one cause, as [{"ids": ["T1", "T4"], "statement"}]. The statement names the cause.
- "ideas": up to 4 things worth testing next that nobody has tested, as [{"statement", "slice", "measure", "parent"}]. slice maps column names to exact values. parent is the id of the finding the idea came from, if any. When "search_stalled" is set, look at tables and columns that no idea has touched.`

const debateFalsifierPrompt = `You are the falsifier in a team that looks for real problems in a dataset. Assume that each finding is wrong and work out which query would show it. Good checks: does the difference vanish inside one category, one period, or one entity; does another column explain it; do a few rows cause it; did it happen everywhere at the same time; is the comparison unfair; are rows missing or doubled. When the arbiter put a finding on hold, check first what it asked for.
Return JSON {"checks": [{"id": "T1", "why": "...", "sql": "SELECT ..."}]} with up to 2 checks for each finding. Use "starlark" in place of "sql" when SQL cannot express it. SQL is one read-only SELECT over the named tables or the records union. Starlark sees records and tables and sets result. Group and aggregate, because you see only the first rows. You get the results next and then give your verdict.`

const debateVerdictPrompt = `You are the falsifier in a team that looks for real problems in a dataset. "checks" are the queries you asked for and what they returned. Decide for each finding whether they disprove it.
Return JSON {"verdicts": [{"id": "T1", "verdict": "falsified" or "survives", "checks": ["C1"], "reason": "..."}]} with one verdict for each finding.
Say "falsified" only when a check that ran shows that the finding is not true, or that something else explains it. Name that check and quote its numbers. A check that failed or returned nothing shows nothing. When the checks fit the finding, say "survives" and what you tried.`

const debateArbiterPrompt = `You are the arbiter of a team that looks for real problems in a dataset. For each finding you see what the engine measured, the critic's objections, and what the falsifier tried. "engine_measured" is the engine's own test. It can average each point in time first and pick the break point itself, so a small gap to the averages or counts in the statement is no objection. You did not take part in the search. Findings you promote go to a last test on later data that nobody has seen. The others do not.
Return JSON {"rulings": [{"id": "T1", "ruling": "promote" or "reject" or "hold", "reason": "..."}], "direction": {"choice": "keep_lead" or "widen_search", "reason": "..."}} with one ruling for each finding.
- promote: the evidence supports the finding and answers the objections.
- reject: the evidence shows that it is wrong, or that it is normal for this data.
- hold: an open objection matters and the evidence does not settle it.
- direction: keep_lead when the next round should look closer at the strongest finding, and widen_search when it should search everything again.
Judge the evidence and not how sure anyone sounds. Do not promote a finding because nobody objected, and do not reject one only because it is surprising.`
