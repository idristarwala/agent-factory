package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	// discoveryLoopMaxTurns is the longest run. Without a spending limit that is
	// enforced, a run gets discoveryShortLoopTurns.
	discoveryLoopMaxTurns   = 15
	discoveryShortLoopTurns = 4
	// diminishingReturnsTurns is how many turns in a row may test ideas and support
	// none of them. failedTurnsLimit is the same for turns in which nothing ran.
	diminishingReturnsTurns = 3
	// unseenPatience is how many times longer a run goes on when parts of the data
	// were never looked at.
	unseenPatience   = 2
	failedTurnsLimit = 4
	// DefaultRunTokens is the limit of one run when the caller sets none.
	DefaultRunTokens = 1_000_000

	discoveryLoopMaxTools  = 32
	shortAnswerTokens      = 8192
	discoveryFindingCap    = 8
	discoveryGenericCap    = 3
	discoveryLoopPurpose   = discoverySpecialistPurpose
	discoveryCriticPurpose = "discovery_critic"
	discoveryPathLoop      = "hypothesis_loop"
	discoveryPathToolScan  = "tool_scan"
	discoveryPathRepair    = "repair_retry"
	discoveryPathDetector  = "pack_detector"
	discoveryPathModelPlan = "model_plan"
)

// Why a run stopped.
const (
	// StopEvidenceResolved means every idea was tested or dropped and the agent
	// had nothing to add.
	StopEvidenceResolved   = "evidence_resolved"
	StopDiminishingReturns = "diminishing_returns"
	StopBudgetExhausted    = "budget_exhausted"
	StopMaxTurns           = "max_turns"
	StopProviderError      = "provider_error"
	StopTimeExhausted      = "time_exhausted"
	StopNoUsableAnswer     = "no_usable_answer"
)

// discoveryKindClaim marks a slice the model named without a query. The engine
// tests the slice itself, on the discovery rows and again on the holdout rows.
const discoveryKindClaim = "slice_claim"

// exploration is the state of one run of the loop.
type exploration struct {
	loop      *Loop
	domain    model.Domain
	req       Request
	records   []map[string]any
	partition string
	keys      []string
	measure   string
	turns     int

	// dictionary, sqlTables, and sqlAliases describe the data. They are read once.
	dictionary [3][]map[string]any
	sqlTables  []string
	sqlAliases map[string]string
	signals    []DiscoverySignal
	mechanisms []string
	scan       []map[string]any
	seen       []observation
	ledger     discoveryLedger
	family     *testFamily

	plan      DiscoveryQueryPlan
	supported []Pattern
	judged    []Pattern
	rejected  []RejectedFinding
	repeated  []RepeatedIdea
	traces    []HypothesisTrace
	asked     map[string]int
	lastErr   error
	// ran is set once anything the agent asked for has run, and worked once it
	// has led to a supported finding.
	ran, worked bool
	failures    int
	// answerRoom is the longest answer limit that was needed so far.
	answerRoom int
	// notes is what the agent last wrote down for itself.
	notes    string
	coverage *coverage
	// testing is set once the agent has looked around and writes its ideas as tests.
	testing bool
	// explaining is set for the last turns, which look for the causes of the findings.
	explaining bool
	turnsEnd   int
}

// runDiscoveryHypothesisLoop lets the agent look at the data, form ideas, and
// test them, turn by turn, until the evidence settles them or a limit is reached.
// The checks a pack ships with are not part of it. See RunDetectorBaseline.
func (l *Loop) runDiscoveryHypothesisLoop(ctx context.Context, d model.Domain, req Request, records []map[string]any, partition string) (DiscoveryQueryPlan, []Pattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if l != nil && !l.RetainCatalogs {
		defer l.CloseCatalogs()
	}
	x := &exploration{loop: l, domain: d, req: req, records: records, partition: partition, family: newTestFamily(), asked: map[string]int{}}
	x.keys = discoverySliceKeys(d, req, records)
	x.measure = inferMeasure(req, records, d.PatternVocab)
	x.plan = DiscoveryQueryPlan{SliceKeys: x.keys, Measure: x.measure, Kind: "starlark", Path: discoveryPathLoop, TimeFields: d.PatternVocab.TimeFields}
	x.turns = discoveryShortLoopTurns
	if req.Budget.Enforced() {
		x.turns = discoveryLoopMaxTurns
	}
	// The general scan and the signals compare slices without knowing what is normal.
	// The agent does not see them, because they pull it toward narrow slices of raw
	// columns. Only the critic does, and it can only reject a finding, so what they
	// compared does not count as tried.
	_, x.scan = l.scanDiscoveryTools(ctx, d, req, records, x.keys, x.measure)
	x.describe()
	req.Team.seed(&x.ledger)

	err := x.run(ctx)
	if err == nil {
		x.explain(ctx)
	}
	return x.finish(ctx, err)
}

func (x *exploration) describe() {
	tables := profileDiscoveryTables(x.records, x.domain.PatternVocab.TimeFields)
	x.signals = scanDiscoverySignals(tables)
	x.coverage = newCoverage(tables)
	x.mechanisms = discoveryMechanisms(x.domain, fitsData(x.domain.PatternVocab, x.records))
	x.dictionary = tableViews(tables)
	x.sqlTables, x.sqlAliases = sqlTableNames(x.records), discoverySQLAliases(x.records)
}

// run takes turns until there is a reason to stop. It returns an error only when
// the model service is gone.
func (x *exploration) run(ctx context.Context) error {
	stale, failed, idle := 0, 0, 0
	var traced obs.Series
	defer traced.End()
	for turn := 1; turn <= x.turns; turn++ {
		if stopped, reason := x.req.Budget.Stopped(); stopped {
			x.stop(StopBudgetExhausted, reason)
			return nil
		}
		x.plan.Turns = turn
		ctx := traced.Next(ctx, "discovery.turn", obs.WithAttrs("agent_factory.turn", turn))
		resp, spend, err := x.ask(ctx, turn)
		if err != nil {
			x.lastErr = err
			switch {
			case errors.Is(err, ErrBudgetExhausted):
				traced.Span().Set("agent_factory.stop_reason", StopBudgetExhausted)
				x.stop(StopBudgetExhausted, StopBudgetExhausted)
				return nil
			case ctx.Err() != nil:
				x.stop(StopTimeExhausted, StopTimeExhausted)
				return nil
			}
			traced.Span().FailErr(err)
			reason := StopProviderError
			if errors.Is(err, errTruncatedAnswer) {
				reason = "truncated"
			}
			x.recovery(reason, err.Error(), "")
			failed++
			gone := strings.Contains(strings.ToLower(err.Error()), "unavailable")
			if gone || len(x.supported) > 0 || failed >= failedTurnsLimit {
				x.stop(StopProviderError, reason)
				x.plan.OriginalError = err.Error()
				if reason == StopProviderError && len(x.supported) == 0 {
					return err
				}
				return nil
			}
			continue
		}
		did := x.turn(ctx, turn, resp, spend)
		traced.Span().Set("agent_factory.findings.count", did.fresh)
		traced.Span().Set("agent_factory.discovery.tested", did.tested > 0)
		traced.Span().FailErr(did.err)
		switch {
		case did.err != nil && !did.ran:
			failed, idle = failed+1, 0
		case did.fresh > 0:
			stale, failed, idle = 0, 0, 0
		case did.tested > 0:
			stale, failed, idle = stale+1, 0, 0
		case did.looked+did.opened+did.closed > 0:
			failed, idle = 0, 0
		default:
			idle++
		}
		open, gaps := x.ledger.count(ledgerOpen), x.coverage.gaps()
		if did.explored == 0 && len(gaps) == 0 || turn >= x.turns*3/5 {
			x.testing = true
		}
		patience := 1
		if len(gaps) > 0 {
			patience = unseenPatience
		}
		switch {
		case failed >= failedTurnsLimit && !x.ran:
			x.stop(StopNoUsableAnswer, discoveryFallbackReason(x.lastErr))
			return nil
		case idle > patience && open == 0 && !did.repeated:
			x.stop(StopEvidenceResolved, "")
			return nil
		case failed >= failedTurnsLimit || stale >= patience*diminishingReturnsTurns && open == 0 || idle > patience:
			x.stop(StopDiminishingReturns, "")
			return nil
		case did.repeated && len(x.supported) == 0:
			x.lastErr = errors.New("the ledger already settled everything in that answer: look somewhere else, or return empty lists")
		case idle > 0 && open == 0 && len(gaps) == 0:
			x.stop(StopEvidenceResolved, "")
			return nil
		case idle > 0:
			left := []error{}
			if open > 0 {
				left = append(left, fmt.Errorf("%d ideas in the ledger are still open: test them or drop them", open))
			}
			if len(gaps) > 0 {
				left = append(left, fmt.Errorf("you have not looked at %s: look there before you finish", strings.Join(gaps[:min(len(gaps), coverageMaxList)], ", ")))
			}
			x.lastErr = errors.Join(left...)
		}
	}
	x.stop(StopMaxTurns, "")
	return nil
}

func (x *exploration) stop(reason, fallback string) {
	x.plan.StopReason = reason
	if fallback != "" && x.plan.Fallback == "" {
		x.plan.Fallback = fallback
	}
}

func (x *exploration) recovery(reason, cause, kind string) {
	x.failures++
	x.loop.recordDiscoveryRecovery(x.domain.ID, x.partition, DiscoveryQueryPlan{Kind: kind, Recovery: reason, OriginalError: cause, Path: discoveryPathLoop, Fallback: reason})
}

// turnSpend is what one turn cost.
type turnSpend struct {
	cost    float64
	tokens  int
	latency int64
}

func (x *exploration) ask(ctx context.Context, turn int) (providers.Response, turnSpend, error) {
	cost, tokens, started := x.req.Budget.SpentCost(), x.req.Budget.SpentTokens(), time.Now()
	resp, err := x.prompt(ctx, turn)
	return resp, turnSpend{
		cost:    math.Max(0, x.req.Budget.SpentCost()-cost),
		tokens:  max(0, x.req.Budget.SpentTokens()-tokens),
		latency: time.Since(started).Milliseconds(),
	}, err
}

// turnOutcome is what one answer led to.
type turnOutcome struct {
	tested, fresh, looked, opened, closed int
	// explored is how many queries the answer wrote to see the data.
	explored int
	// repeated is set when the answer only held ideas that are already settled.
	ran, repeated bool
	err           error
}

// turn does everything one answer asked for. A part that fails is reported back
// and does not discard the others.
func (x *exploration) turn(ctx context.Context, turn int, resp providers.Response, spend turnSpend) turnOutcome {
	out := turnOutcome{}
	x.lastErr = nil
	found := []Pattern{}
	calls := allowedDiscoveryToolCalls(x.loop.discoveryToolDefs(x.domain), resp.ToolCalls)
	if len(calls) > 0 {
		hits, notes := x.loop.executeDiscoveryToolCalls(ctx, x.domain, x.req, x.records, x.keys, x.measure, calls)
		for i, note := range notes {
			item := observation{Turn: turn, Kind: "tool", Query: asString(note["tool"]) + " " + clipDiscoveryText(calls[i].Function.Arguments, 400), Result: note["result"], Error: asString(note["error"])}
			if x.observe(item) {
				out.looked++
			}
			out.ran = out.ran || item.Error == ""
		}
		found = append(found, hits...)
	}
	src := discoveryResponseMap(resp)
	parsed := parseDiscoveryPlan(resp, DiscoveryQueryPlan{SliceKeys: x.keys, Measure: x.measure, TimeFields: x.domain.PatternVocab.TimeFields})
	if notes := first(asString(src["notes"]), asString(src["answer"])); notes != "" {
		x.notes = clipDiscoveryText(notes, maxNotes)
	}
	if src != nil {
		out.explored = len(findingsFromAny(src["explore"]))
		looked, err := x.look(ctx, turn, src["explore"], parsed)
		out.looked += looked
		out.ran = out.ran || looked > 0
		out.err = err
	}
	hits, tried, err := x.loop.runDiscoveryTurn(ctx, parsed, resp, x.domain, x.req, x.records)
	x.loop.recordDiscoveryPlan(x.domain.ID, x.partition, turn, parsed, hits, err)
	if err != nil {
		out.err = errors.Join(out.err, err)
	}
	found = append(found, hits...)
	out.ran = out.ran || tried && (err == nil || len(hits) > 0)

	from, known := len(x.traces), len(x.repeated)
	out.tested, out.fresh = x.judge(ctx, turn, found, parsed, spend)
	out.repeated = tried && out.tested == 0 && out.looked == 0 && len(x.judged)+len(x.repeated) > 0
	shareTurnSpend(x.traces[from:], spend.cost, spend.tokens)
	if src != nil {
		out.opened = x.ledger.open(src["hypotheses"], turn)
		if x.explaining {
			taken, err := x.addCauses(src["causes"], turn)
			out.closed, out.err = taken, errors.Join(out.err, err)
		}
		closed, err := x.ledger.drop(src["dropped"], turn, x.ranQuery)
		out.closed, out.err = out.closed+closed, errors.Join(out.err, err)
	}
	x.ran = x.ran || out.ran
	if again := x.repeated[known:]; len(again) > 0 {
		names := []string{}
		for _, idea := range again {
			names = appendNew(names, idea.ID)
		}
		out.err = errors.Join(out.err, repeatedError(names))
	}
	x.lastErr = out.err
	switch {
	case !tried && len(calls) == 0 && out.looked+out.opened+out.closed == 0 && out.err == nil && !emptyAnswerIsValid(src):
		reason := emptyPlanReason(resp)
		out.err = fmt.Errorf("%s", reason)
		if asString(src["notes"]) != "" {
			out.err = errors.New("your answer had notes and nothing to run, so nothing ran: put your queries in \"explore\"")
		}
		x.lastErr = out.err
		x.recovery(reason, reason, "")
	case !tried && src != nil && emptyAnswerIsValid(src):
		// Nothing to report is an answer.
		x.ran = true
	case tried && out.fresh == 0 && !x.worked && len(x.repeated) == known:
		if x.lastErr == nil && out.tested == 0 && len(found) == 0 {
			x.lastErr = fmt.Errorf("plan confirmed nothing")
		}
		cause := "plan confirmed nothing"
		if x.lastErr != nil {
			cause = x.lastErr.Error()
		}
		x.recovery("empty_findings", cause, parsed.Kind)
	}
	return out
}

// emptyAnswerIsValid reports whether an answer without any work in it follows the
// format, so that it means the agent is done.
func emptyAnswerIsValid(src map[string]any) bool {
	for _, key := range []string{"findings", "tests", "explore", "hypotheses", "dropped", "causes"} {
		if list, ok := src[key].([]any); ok && len(list) == 0 {
			return true
		}
	}
	return false
}

// look runs the queries an answer wrote to see the data. What they return is an
// observation for the next turn. It is not a finding.
func (x *exploration) look(ctx context.Context, turn int, raw any, plan DiscoveryQueryPlan) (int, error) {
	looked, errs := 0, []error{}
	for i, row := range findingsFromAny(raw) {
		if i == explorePerTurn {
			errs = append(errs, fmt.Errorf("only %d explore queries run on each turn", explorePerTurn))
			break
		}
		query := plan
		query.SQL, query.Starlark, query.Kind = asString(row["sql"]), asString(row["starlark"]), ""
		if !PlanHasQuery(query) {
			continue
		}
		query.Kind = discoveryPlanKind(query)
		item := observation{Turn: turn, Kind: query.Kind, Query: DiscoveryPlanQuery(query)}
		result, _, err := x.loop.queryDiscovery(ctx, query, x.domain, x.req, x.records)
		if err != nil {
			item.Error = redactDiscoveryError(err)
			errs = append(errs, fmt.Errorf("explore: %s", item.Error))
		} else {
			item.Result, item.Rows = clipObservation(result)
			// Each group the agent reads is a comparison it could go on to report.
			x.family.addLook(result, item.Rows, item.Query)
			x.coverage.read(item.Query)
		}
		if x.observe(item) && err == nil {
			looked++
		}
	}
	return looked, errors.Join(errs...)
}

// observe keeps one result. A query that ran before moves to the end, so the agent
// sees its result in full again. That counts as a look only when the earlier result
// may have been shortened since, or the agent could ask the same thing forever.
func (x *exploration) observe(item observation) bool {
	key := item.Kind + "\x00" + strings.Join(strings.Fields(item.Query), " ")
	last, known := x.asked[key]
	x.asked[key] = item.Turn
	if known {
		for i, old := range x.seen {
			if old.Kind+"\x00"+strings.Join(strings.Fields(old.Query), " ") == key {
				x.seen = append(x.seen[:i:i], x.seen[i+1:]...)
				break
			}
		}
	}
	x.seen = append(x.seen, item)
	return !known || item.Turn > last+1
}

// ranQuery reports whether a query has returned a result in this run.
func (x *exploration) ranQuery(query string) bool {
	want := strings.Join(strings.Fields(query), " ")
	for _, item := range x.seen {
		if item.Error == "" && strings.Join(strings.Fields(item.Query), " ") == want {
			return true
		}
	}
	return false
}

// clipObservation keeps the first rows that fit, and says how many there were.
func clipObservation(raw any) (any, int) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return clipDiscoveryText(fmt.Sprint(raw), exploreMaxBytes), 1
	}
	var decoded any
	if json.Unmarshal(encoded, &decoded) != nil {
		return clipDiscoveryText(string(encoded), exploreMaxBytes), 1
	}
	rows, ok := decoded.([]any)
	if !ok {
		count := 1
		if fields, isMap := decoded.(map[string]any); isMap {
			count = max(1, len(fields))
		}
		if len(encoded) > exploreMaxBytes {
			return clipDiscoveryText(string(encoded), exploreMaxBytes), count
		}
		return decoded, count
	}
	kept, size := []any{}, 0
	for _, row := range rows {
		line, _ := json.Marshal(row)
		if size += len(line); len(kept) == exploreMaxRows || size > exploreMaxBytes {
			break
		}
		kept = append(kept, row)
	}
	return kept, len(rows)
}

// judge tests what a turn found and writes the verdict, with its reasons, into
// the ledger. It returns how many ideas were new and how many were supported.
func (x *exploration) judge(ctx context.Context, turn int, found []Pattern, parsed DiscoveryQueryPlan, spend turnSpend) (tested, fresh int) {
	x.family.add(found, x.records, parsed.Measure)
	path := discoveryPathModelPlan
	switch {
	case x.worked:
		path = discoveryPathLoop
	case x.failures > 0:
		path = discoveryPathRepair
	}
	for _, hit := range filterDiscoveryFindings(found, x.records, parsed) {
		if x.known(hit) {
			continue
		}
		if id := x.req.Team.settled(hit); id != "" {
			x.repeated = append(x.repeated, RepeatedIdea{ID: id, Pattern: hit})
			continue
		}
		tested++
		x.coverage.tested(hit)
		hit.Path, hit.Measure = path, first(hit.Measure, parsed.Measure)
		for _, old := range x.supported {
			if old.Measure == hit.Measure && !old.LevelShift {
				hit.alsoWrong = append(hit.alsoWrong, old.Slice)
			}
		}
		status, reasons := ledgerSupported, []string(nil)
		switch {
		case hit.PValue > learning.DefaultAlpha:
			status, reasons = ledgerRejected, []string{chanceReason(hit)}
		case !DiscoveryEffectPasses(hit, x.records, hit.Measure):
			status, reasons = ledgerRejected, []string{"the difference is too small to matter"}
		default:
			verdict := VerifyFinding(hit, x.records, parsed)
			hit.Checks = verdict.Checks
			if !verdict.Passed {
				status, reasons = ledgerRejected, verdict.Reasons
				break
			}
			if hit.Basis != nil && hit.Basis.Query != "" {
				made := x.loop.queryMakesTheDifference(ctx, hit, x.domain, x.req, x.records)
				reason := ""
				if made {
					reason = "the values query shows the same difference on rows dealt out at random, so the query makes it: remove filters on the result, special cases, and running totals"
					status, reasons = ledgerRejected, []string{reason}
				}
				hit.Checks = append(hit.Checks, FindingCheck{Name: "query_bias", Passed: !made, Reason: reason})
			}
		}
		x.judged = append(x.judged, hit)
		x.ledger.settle(hit, status, turn, reasons)
		x.traces = append(x.traces, hypothesisTrace(x.domain.ID, x.req, x.partition, hit, parsed, turn, spend.cost, spend.tokens, spend.latency, status))
		if status != ledgerSupported {
			x.rejected = append(x.rejected, RejectedFinding{Hit: hit, Reasons: reasons})
			continue
		}
		fresh++
		x.supported = append(x.supported, hit)
		if x.worked {
			continue
		}
		x.worked = true
		first := x.plan
		x.plan = parsed
		x.plan.Kind, x.plan.Path, x.plan.Turns = discoveryPlanKind(parsed), path, turn
		if !PlanHasQuery(parsed) {
			x.plan.Kind = hit.QueryKind
		}
		if x.failures > 0 {
			x.plan.Recovered, x.plan.Recovery, x.plan.OriginalError = true, path, first.OriginalError
		}
	}
	return tested, fresh
}

// chanceReason says what the engine measured, so the agent can tell a wrong idea
// from a wrong measurement.
func chanceReason(hit Pattern) string {
	if hit.LevelShift && (hit.BeforeLevel != 0 || hit.AfterLevel != 0) {
		return fmt.Sprintf("the difference could be chance (p=%.3g): %s went from %.4g to %.4g over %d readings", hit.PValue, hit.Measure, hit.BeforeLevel, hit.AfterLevel, hit.Support)
	}
	return fmt.Sprintf("the difference could be chance (p=%.3g): %s differs by %.4g on %d readings", hit.PValue, hit.Measure, hit.Effect, hit.Support)
}

func (x *exploration) isSupported(hit Pattern) bool {
	for _, old := range x.supported {
		if sameSlice(old.Slice, hit.Slice) && old.Mechanism == hit.Mechanism && old.Measure == hit.Measure && old.Basis.identity() == hit.Basis.identity() {
			return true
		}
	}
	return false
}

// known reports whether an idea was already judged. One change in one series
// gets one name.
func (x *exploration) known(hit Pattern) bool {
	for _, old := range x.judged {
		if fmt.Sprint(old.Slice) != fmt.Sprint(hit.Slice) {
			continue
		}
		if old.Basis != nil && hit.Basis != nil && old.Basis.Past == hit.Basis.Past && old.Measure == hit.Measure && x.isSupported(old) {
			return true
		}
		if old.Basis.identity() != hit.Basis.identity() {
			continue
		}
		sameChange := old.LevelShift && hit.LevelShift && old.Measure == hit.Measure && changeKind(old.Mechanism) == changeKind(hit.Mechanism)
		if old.Mechanism == hit.Mechanism && old.Measure == first(hit.Measure, x.measure) || sameChange {
			return true
		}
	}
	return false
}

// finish puts the surviving ideas through the final gates together, counted
// against every comparison the run made.
func (x *exploration) finish(ctx context.Context, runErr error) (DiscoveryQueryPlan, []Pattern, error) {
	if runErr != nil {
		stampPlanSpend(&x.plan, x.req, x.traces)
		return x.plan, nil, runErr
	}
	x.plan.HypothesesTested = x.family.total()
	combined := append([]Pattern{}, x.supported...)
	combined = filterDiscoveryFindings(combined, x.records, x.plan)
	if x.req.Team == nil || !x.req.Team.Reviewed {
		combined = x.loop.criticDiscoveryFindings(ctx, x.domain, x.req, combined, x.scan, x.signals, x.mechanisms)
	}
	combined, rejected := verifyDiscoveryFindings(onePerProblem(combined), x.records, x.plan)
	x.loop.recordRejectedFindings(rejected)
	x.plan.Rejected, x.plan.Repeated = append(x.rejected, rejected...), x.repeated
	combined = x.mergeSameProblem(ctx, combined)
	if !x.worked {
		x.plan.Path = discoveryPathLoop
		if x.failures > 0 {
			x.plan.Fallback = first(x.plan.Fallback, discoveryFallbackReason(x.lastErr))
			if x.lastErr != nil {
				x.plan.OriginalError = x.lastErr.Error()
			}
		}
	}
	for i := range combined {
		combined[i].Path = first(combined[i].Path, x.plan.Path)
	}
	stampPlanSpend(&x.plan, x.req, x.traces)
	x.loop.event("discovery_loop_finished", map[string]any{
		"domain_id": x.domain.ID, "partition": x.partition, "stop_reason": x.plan.StopReason, "turns": x.plan.Turns,
		"hypotheses_tested": x.plan.HypothesesTested, "findings": len(combined),
	})
	if len(combined) == 0 && !x.ran && x.plan.StopReason != StopBudgetExhausted {
		cause := "the model gave no answer that could run"
		if x.lastErr != nil {
			cause = x.lastErr.Error()
		}
		return x.plan, nil, fmt.Errorf("%w: %s", ErrDidNotRun, cause)
	}
	return x.plan, combined, nil
}

func (x *exploration) prompt(ctx context.Context, turn int) (providers.Response, error) {
	var provider providers.Provider
	if x.loop != nil && x.loop.Host != nil {
		provider = x.loop.Host.WorkerProvider()
	}
	// The tools test one series at a time. They come with the tests, so that the
	// agent first gets to know the data.
	// The tools of an outside server are another place to look, so they are always there.
	tools := x.loop.discoveryToolDefs(x.domain)
	if !x.testing {
		outside := outsideTools(x.loop.discoveryRegistryTools(x.domain))
		tools = slices.DeleteFunc(tools, func(tool providers.ToolDef) bool { return !outside[tool.Function.Name] })
	}
	rules := x.loop.ruleStatements(x.domain.ID)
	req, err := fitPrompt(x.req.MaxPromptTokens, func(view promptView) providers.Request {
		snapshot := map[string]any{
			"question":     clipDiscoveryText(x.req.Question, 4000),
			"partition":    x.partition,
			"group_by":     presentColumns(x.req.GroupBy, x.records),
			"measures":     x.req.Measures,
			"tables":       x.dictionary[view.tables],
			"time_fields":  x.domain.PatternVocab.TimeFields,
			"record_count": len(x.records),
			"sql_table":    "records",
			"sql_tables":   x.sqlTables,
			"sql_aliases":  x.sqlAliases,
			"turn":         turn,
			"max_turns":    max(x.turns, x.turnsEnd),
			"ledger":       ledgerView(x.ledger, view),
			"observations": observationView(x.seen, view),
			"tools":        toolNames(tools),
		}
		if x.notes != "" {
			snapshot["notes"] = x.notes
		}
		if unseen := x.coverage.unseen(); unseen != nil {
			snapshot["not_looked_at"] = unseen
		}
		if x.testing {
			snapshot["slice_keys"], snapshot["measure"], snapshot["mechanisms"] = x.keys, x.measure, x.mechanisms
		}
		if len(x.req.Memory) > 0 && !x.req.CleanMemory {
			verified, synthesis := SplitMemory(x.req.Memory)
			if len(verified) > 0 {
				snapshot["discovery_memory"] = MemoryMaps(verified)
			}
			if len(synthesis) > 0 && view.synthesis {
				snapshot["discovery_synthesis"] = MemoryMaps(synthesis)
			}
		}
		if len(rules) > 0 {
			snapshot["rules"] = rules
		}
		instructions := x.instructions(turn)
		if team := x.req.Team.view(x.req.MaxPromptTokens); team != nil {
			snapshot["team"] = team
			instructions += teamPrompt
		}
		if x.lastErr != nil {
			snapshot["previous_error"] = clipDiscoveryText(redactDiscoveryError(x.lastErr), 2000)
		}
		return providers.Request{
			Purpose:             discoveryLoopPurpose,
			Instructions:        WithGuidance(instructions, x.domain.Skill),
			Snapshot:            snapshot,
			Tools:               tools,
			JSONSchema:          discoveryPlanSchema(x.testing, x.explaining),
			JSONSchemaName:      "discovery_query_plan",
			MaxTokens:           x.answerTokens(),
			Temperature:         x.req.Temperature,
			TemperatureSet:      x.req.TemperatureSet || x.req.Temperature != nil,
			Seed:                x.req.Seed,
			SkipTruncationRetry: true,
		}
	})
	if err != nil {
		return providers.Response{}, err
	}
	resp, used, err := x.loop.completeDiscoveryTurn(ctx, provider, req, x.req.Budget)
	// An answer that needed more room will need it again. Asking for it up front
	// saves sending the whole prompt twice.
	x.answerRoom = max(x.answerRoom, used)
	return resp, err
}

func (x *exploration) modelID() string {
	if x.loop == nil || x.loop.Host == nil {
		return ""
	}
	return providers.ModelOf(x.loop.Host.WorkerProvider())
}

// answerTokens is how long the next answer may be. A longer limit costs nothing
// until it is used, but the budget has to set it aside, so a small one gets less.
func (x *exploration) answerTokens() int {
	room := max(x.answerRoom, providers.MaxTokensCap)
	if limit := x.req.Budget.MaxTokens(); limit > 0 && limit-x.req.Budget.CommittedTokens() < 8*room {
		room = shortAnswerTokens
	}
	if limit := x.req.Budget.MaxCost(); limit > 0 && limit-x.req.Budget.CommittedCost() < 8*WorstCaseCost(x.modelID(), 0, room, budgetUnitCosts(x.req.Budget)) {
		room = shortAnswerTokens
	}
	return room
}

func stampPlanSpend(plan *DiscoveryQueryPlan, req Request, traces []HypothesisTrace) {
	if plan == nil {
		return
	}
	plan.Traces = append([]HypothesisTrace{}, traces...)
	if req.Budget != nil {
		plan.CostUSD = req.Budget.SpentCost()
		plan.TokensUsed = req.Budget.SpentTokens()
	}
}

func hypothesisTrace(domainID string, req Request, partition string, hit Pattern, plan DiscoveryQueryPlan, turn int, cost float64, tokens int, latency int64, verdict string) HypothesisTrace {
	queries := []string{}
	if q := strings.TrimSpace(hit.Query); q != "" {
		queries = append(queries, q)
	}
	if q := strings.TrimSpace(plan.SQL); q != "" {
		queries = append(queries, q)
	}
	if q := strings.TrimSpace(plan.Starlark); q != "" {
		queries = append(queries, q)
	}
	return HypothesisTrace{
		ID: ids.New("dtr"), DomainID: domainID, InvestigationID: req.InvestigationID,
		Hypothesis: hit.Mechanism + " " + fmt.Sprint(hit.Slice), Mechanism: hit.Mechanism,
		Measure: first(hit.Measure, plan.Measure), Slice: hit.Slice,
		Turn: turn, Partition: partition, CostUSD: cost, Tokens: tokens, LatencyMS: latency,
		Queries: uniqueNonEmpty(queries), Verdict: verdict,
	}
}

func shareTurnSpend(traces []HypothesisTrace, cost float64, tokens int) {
	if len(traces) == 0 {
		return
	}
	shareCost := cost / float64(len(traces))
	shareTokens := tokens / len(traces)
	for i := range traces {
		traces[i].CostUSD = shareCost
		traces[i].Tokens = shareTokens
	}
}

// runDiscoveryTurn tests everything one answer proposed: slices it named, event
// tests it filled in, and a query it wrote. One part that fails does not discard
// the others.
func (l *Loop) runDiscoveryTurn(ctx context.Context, plan DiscoveryQueryPlan, resp providers.Response, d model.Domain, req Request, records []map[string]any) ([]Pattern, bool, error) {
	found, errs := []Pattern{}, []string{}
	tried := false
	queries := []DiscoveryQueryPlan{}
	if src := discoveryResponseMap(resp); src != nil {
		if tests := parseDiscoveryTests(src["tests"]); len(tests) > 0 {
			script, err := discoveryTestScript(tests)
			if err != nil {
				errs = append(errs, err.Error())
			} else {
				queries = append(queries, DiscoveryQueryPlan{Kind: "starlark", Starlark: script, Measure: plan.Measure, SliceKeys: plan.SliceKeys})
			}
		}
	}
	if PlanHasQuery(plan) {
		queries = append(queries, plan)
	}
	for _, query := range queries {
		tried = true
		hits, err := l.ExecuteDiscoveryPlan(ctx, query, d, req, records)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		found = append(found, hits...)
	}
	if named := findingsFromModelResponse(resp, plan); hasSliceFindings(named) {
		tried = true
		ready := named[:0]
		for _, hit := range named {
			hit.QueryKind, hit.Query = discoveryKindClaim, ""
			if err := l.readyClaim(ctx, &hit, d, req, records); err != nil {
				errs = append(errs, fmt.Sprintf("finding %s %v: %s", hit.Mechanism, hit.Slice, redactDiscoveryError(err)))
				continue
			}
			ready = append(ready, hit)
		}
		named = ready
		// Queries come first. The same slice found by a query keeps the query, which
		// the holdout can repeat even when the event is over by then.
		found = append(found, scoreDiscoveryFindings(named, records, plan)...)
	}
	if len(errs) > 0 {
		return found, tried, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return found, tried, nil
}

// readyClaim settles how a named slice is measured before it is tested. A name for
// a change is tested as a change, against the slice's own past.
func (l *Loop) readyClaim(ctx context.Context, hit *Pattern, d model.Domain, req Request, records []map[string]any) error {
	if !sliceHasValues(hit.Slice) {
		return nil
	}
	if !pinsDown(hit.Slice) && (hit.Basis == nil || !hit.Basis.Past) {
		return errors.New("a whole table has nothing to be compared with: name the part of it that is wrong, or compare it with its own past")
	}
	if hit.Basis != nil {
		return l.measureBasis(ctx, hit, d, req, records, false)
	}
	if !anyMeasure(records, hit.Measure) {
		return fmt.Errorf("no row has a number in the column %q: for a value that has to be computed, add the query that computes it under values", hit.Measure)
	}
	if changeKind(hit.Mechanism) == "" {
		return nil
	}
	change := *hit
	change.Basis = &Basis{Past: true}
	if err := l.measureBasis(ctx, &change, d, req, records, false); err == nil {
		*hit = change
	}
	return nil
}

func discoveryResponseMap(resp providers.Response) map[string]any {
	src := resp.Parsed
	if src == nil {
		src = nestedPlanMap(resp.Text)
	}
	return unwrapDiscoveryPlan(src)
}

func discoveryFallbackReason(cause error) string {
	if cause == nil {
		return "no_confirmed_findings"
	}
	msg := strings.ToLower(cause.Error())
	switch {
	case strings.Contains(msg, "truncat"):
		return "truncated"
	case strings.Contains(msg, "empty"):
		return "empty_response"
	case strings.Contains(msg, "unparse"):
		return "unparseable"
	case strings.Contains(msg, "confirmed nothing"):
		return "empty_findings"
	case strings.Contains(msg, "nested"):
		return "nested_plan"
	default:
		return "execution_error"
	}
}

// ErrDidNotRun means no query, test, or look at the data ever ran. It is not
// evidence that the data holds no pattern.
var ErrDidNotRun = errors.New("discovery did not run")

var errTruncatedAnswer = errors.New("truncated discovery response")

// completeDiscoveryTurn asks for one answer. One that is cut off gets a second try
// with more room. It also returns the limit that was enough.
func (l *Loop) completeDiscoveryTurn(ctx context.Context, provider providers.Provider, req providers.Request, budget *Budget) (providers.Response, int, error) {
	if provider == nil {
		return providers.Response{}, 0, fmt.Errorf("discovery provider is unavailable")
	}
	resp, err := budgetedComplete(ctx, provider, req, budget)
	if err != nil || !truncatedAnswer(resp) {
		return resp, req.MaxTokens, err
	}
	retry := req
	retry.SkipTruncationRetry = true
	retry.MaxTokens = providers.EscalateMaxTokens(req.MaxTokens, true)
	resp, err = budgetedComplete(ctx, provider, retry, budget)
	if err != nil || !truncatedAnswer(resp) {
		return resp, retry.MaxTokens, err
	}
	compact := req
	compact.SkipTruncationRetry = true
	compact.ReasoningEffort = "none"
	compact.MaxTokens = 2048
	compact.Instructions = strings.TrimSpace(req.Instructions + "\nYour last answer was too long. Return one short JSON object with at most two explore queries and two findings. Do not add commentary.")
	resp, err = budgetedComplete(ctx, provider, compact, budget)
	if err != nil {
		return resp, retry.MaxTokens, err
	}
	if truncatedAnswer(resp) {
		return resp, retry.MaxTokens, errTruncatedAnswer
	}
	return resp, retry.MaxTokens, nil
}

func budgetedComplete(ctx context.Context, provider providers.Provider, req providers.Request, budget *Budget) (providers.Response, error) {
	if req.MaxTokens <= 0 {
		req.MaxTokens = providers.DefaultMaxTokens
	}
	req.SkipTruncationRetry = true
	promptTokens := EstimatePromptTokens(req)
	reserveTokens := req.MaxTokens
	// A refused response format can bill a second call inside Complete.
	if req.JSONSchema != nil {
		reserveTokens += req.MaxTokens
		promptTokens *= 2
	}
	hold, err := budget.Reserve(providers.ModelOf(provider), promptTokens, reserveTokens)
	if err != nil {
		return providers.Response{}, err
	}
	resp, callErr := provider.Complete(ctx, req)
	if callErr != nil {
		if ctx != nil && ctx.Err() != nil {
			budget.ChargeUncertain(hold)
		} else if resp.Usage.TotalTokens == 0 && resp.Usage.PromptTokens == 0 && resp.Usage.CompletionTokens == 0 {
			budget.ChargeUncertain(hold)
		} else {
			usage := usageOrEstimate(req, resp)
			budget.Settle(hold, PriceUsage(providers.ModelOf(provider), usage, budgetUnitCosts(budget)), usage.TotalTokens)
		}
		return resp, callErr
	}
	usage := usageOrEstimate(req, resp)
	budget.Settle(hold, PriceUsage(providers.ModelOf(provider), usage, budgetUnitCosts(budget)), usage.TotalTokens)
	return resp, nil
}

func budgetUnitCosts(budget *Budget) map[string]float64 {
	if budget == nil {
		return nil
	}
	return budget.unitCosts
}

const discoveryMaxScript = 32768

func DiscoveryFindingSource(path string) string {
	switch path {
	case discoveryPathDetector:
		return discoveryPathDetector
	case discoveryPathToolScan:
		return discoveryPathToolScan
	case "":
		return discoveryPathModelPlan
	default:
		return discoveryPathModelPlan
	}
}

func (l *Loop) recordDiscoveryPlan(domainID, partition string, turn int, plan DiscoveryQueryPlan, found []Pattern, err error) {
	if l == nil || l.Host == nil {
		return
	}
	payload := map[string]any{
		"domain_id":  domainID,
		"partition":  partition,
		"turn":       turn,
		"kind":       plan.Kind,
		"measure":    plan.Measure,
		"findings":   len(found),
		"starlark":   clipDiscoveryText(plan.Starlark, 4000),
		"sql":        clipDiscoveryText(plan.SQL, 2000),
		"slice_keys": plan.SliceKeys,
	}
	if err != nil {
		payload["error"] = err.Error()
	}
	l.event("discovery_plan_executed", payload)
}

func clipDiscoveryText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit]
}

func (l *Loop) discoveryRegistryTools(d model.Domain) []Tool {
	if l == nil || l.Host == nil {
		return nil
	}
	return l.Host.DiscoveryTools(d)
}

func (l *Loop) discoveryToolDefs(d model.Domain) []providers.ToolDef {
	registered := l.discoveryRegistryTools(d)
	out := make([]providers.ToolDef, 0, len(registered))
	for _, tool := range registered {
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func (l *Loop) callDiscoveryRegistryTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error) {
	if l == nil || l.Host == nil {
		return nil, fmt.Errorf("unknown discovery tool %s", name)
	}
	_, span := obs.Start(ctx, "execute_tool "+name, obs.WithAttrs("gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", name))
	out, err := l.Host.CallDiscoveryTool(d, name, args)
	span.FailErr(err)
	span.End()
	return out, err
}

func (l *Loop) scanDiscoveryTools(ctx context.Context, d model.Domain, req Request, records []map[string]any, keys []string, measure string) ([]Pattern, []map[string]any) {
	notes := []map[string]any{}
	found := []Pattern{}
	called := 0
	for _, tool := range l.discoveryRegistryTools(d) {
		if called >= discoveryLoopMaxTools {
			break
		}
		if tool.Outside || skipDiscoveryForecastScan(tool.Name) {
			continue
		}
		args := defaultDiscoveryToolArgs(tool, records, keys, measure, req)
		if args == nil {
			continue
		}
		called++
		raw, err := l.callDiscoveryRegistryTool(ctx, d, tool.Name, args)
		note := map[string]any{"tool": tool.Name, "ok": err == nil}
		if err != nil {
			note["error"] = redactDiscoveryError(err)
			notes = append(notes, note)
			continue
		}
		note["result"] = safeToolNoteResult(raw)
		notes = append(notes, note)
		found = append(found, findingsFromToolResult(tool.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(tool.Name, raw, records, keys, measure, d.PatternVocab.TimeFields...)...)
	}
	return filterDiscoveryFindings(found, records, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, TimeFields: d.PatternVocab.TimeFields}), notes
}

func (l *Loop) executeDiscoveryToolCalls(ctx context.Context, d model.Domain, req Request, records []map[string]any, keys []string, measure string, calls []providers.ToolCall) ([]Pattern, []map[string]any) {
	found := []Pattern{}
	notes := []map[string]any{}
	limit := len(calls)
	if limit > discoveryLoopMaxTools {
		limit = discoveryLoopMaxTools
	}
	outside := outsideTools(l.discoveryRegistryTools(d))
	for i := 0; i < limit; i++ {
		call := calls[i]
		args := map[string]any{}
		if strings.TrimSpace(call.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		}
		if !outside[call.Function.Name] {
			args = mergeDiscoveryToolArgs(args, records, keys, measure, req)
		}
		raw, err := l.callDiscoveryRegistryTool(ctx, d, call.Function.Name, args)
		note := map[string]any{"tool": call.Function.Name, "ok": err == nil}
		if err != nil {
			note["error"] = redactDiscoveryError(err)
			notes = append(notes, note)
			continue
		}
		note["result"] = safeToolNoteResult(raw)
		notes = append(notes, note)
		if outside[call.Function.Name] {
			continue
		}
		found = append(found, findingsFromToolResult(call.Function.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(call.Function.Name, raw, records, keys, measure, d.PatternVocab.TimeFields...)...)
	}
	return found, notes
}

func defaultDiscoveryToolArgs(tool Tool, records []map[string]any, keys []string, measure string, req Request) map[string]any {
	props := schemaProperties(tool.InputSchema)
	if len(props) == 0 {
		return mergeDiscoveryToolArgs(map[string]any{}, records, keys, measure, req)
	}
	args := map[string]any{}
	if _, ok := props["records"]; ok {
		args["records"] = records
	}
	if _, ok := props["group_by"]; ok {
		if len(keys) == 0 {
			return nil
		}
		args["group_by"] = keys
	}
	if _, ok := props["outcome"]; ok {
		args["outcome"] = measure
	}
	if _, ok := props["measure"]; ok {
		args["measure"] = measure
	}
	if _, ok := props["values"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["values"] = values
	}
	if _, ok := props["history"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["history"] = values
	}
	if _, ok := props["sales"]; ok {
		sales := seriesFromRecords(records, firstPresentMeasure(records, "sales_qty", measure))
		inventory := seriesFromRecords(records, firstPresentMeasure(records, "on_hand", "inventory"))
		if len(sales) == 0 || len(inventory) == 0 {
			return nil
		}
		args["sales"] = sales
		args["inventory"] = inventory
	}
	if _, ok := props["rows"]; ok {
		args["rows"] = records
	}
	if _, ok := props["logs"]; ok {
		logs, metrics, traces := splitTelemetry(records)
		if len(logs)+len(metrics)+len(traces) == 0 {
			return nil
		}
		args["logs"] = logs
		args["metrics"] = metrics
		args["traces"] = traces
	}
	for _, key := range stringSlice(tool.InputSchema["required"]) {
		if _, ok := args[key]; !ok {
			return nil
		}
	}
	if len(args) == 0 {
		return nil
	}
	return args
}

func mergeDiscoveryToolArgs(args map[string]any, records []map[string]any, keys []string, measure string, req Request) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["records"]; !ok {
		args["records"] = records
	}
	if _, ok := args["group_by"]; !ok && len(keys) > 0 {
		args["group_by"] = keys
	}
	if _, ok := args["outcome"]; !ok && measure != "" {
		args["outcome"] = measure
	}
	if _, ok := args["measure"]; !ok && measure != "" {
		args["measure"] = measure
	}
	if _, ok := args["values"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["values"] = values
		}
	}
	if _, ok := args["history"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["history"] = values
		}
	}
	_ = req
	return args
}

func schemaProperties(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	return props
}

func skipDiscoveryForecastScan(name string) bool {
	switch name {
	case "detect_regime_shifts", "residual_regime_critic":
		return false
	case "forecast_series", "backtest_forecast", "select_forecast_model", "forecast_tsfm",
		"classify_demand_pattern", "forecast_intermittent", "impute_stockouts", "reconcile_hierarchy",
		"calibrate_intervals", "forecast_global_panel":
		return true
	default:
		return false
	}
}

func firstPresentMeasure(records []map[string]any, names ...string) string {
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, rec := range records {
			if _, ok := measureValue(rec, name); ok {
				return name
			}
		}
	}
	return ""
}

func findingsFromForecastResult(tool string, raw any, records []map[string]any, keys []string, measure string, timeFields ...string) []Pattern {
	if poolsSeries(records, keys, measure, timeFields...) {
		// The tool read several series as one. Look inside each series instead.
		if tool == "detect_regime_shifts" {
			return seriesChanges(records, keys, measure, timeFields...)
		}
		return nil
	}
	// A tool answers with types of its own inside the map, so read it as JSON.
	var payload map[string]any
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &payload) != nil || payload == nil {
		return nil
	}
	slice := forecastSeriesSlice(records, keys, measure)
	if !sliceHasValues(slice) {
		return nil
	}
	var indexes []int
	switch tool {
	case "residual_regime_critic":
		if confirmed, _ := payload["confirmed"].(bool); confirmed {
			indexes = append(indexes, int(asFloatVal(payload["index"])))
		}
	case "detect_regime_shifts":
		for _, row := range findingsFromAny(payload["regimes"]) {
			indexes = append(indexes, int(asFloatVal(row["index"])))
		}
	}
	values := seriesFromRecords(records, measure)
	best := Pattern{PValue: 1}
	for _, idx := range indexes {
		p, effect := levelShiftTest(values, idx)
		if p >= best.PValue {
			continue
		}
		best = Pattern{
			Mechanism: "regime_shift", Slice: slice, Support: len(values), PValue: p, Effect: effect,
			Onset: seriesStampAt(records, measure, idx), Measure: measure,
			SliceKeys: append([]string{}, keys...), QueryKind: "tool", Query: tool, Path: discoveryPathToolScan, LevelShift: true,
		}
	}
	if best.PValue > learning.DefaultAlpha {
		return nil
	}
	return []Pattern{best}
}

// levelShiftTest compares one series before and after a change point. A regime
// claim is about time, so a slice-versus-rest test does not apply to it. Related
// neighbours count for less, and the p-value is multiplied by the number of
// positions the change-point search could have picked.
func levelShiftTest(values []float64, index int) (float64, float64) {
	if index < 2 || index > len(values)-2 {
		return 1, 0
	}
	before, after := values[:index], values[index:]
	left, right := meanOf(before), meanOf(after)
	effect := right - left
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return 1, effect
	}
	cross, total := 0.0, 0.0
	for _, segment := range []struct {
		values []float64
		mean   float64
	}{{before, left}, {after, right}} {
		for i, v := range segment.values {
			total += (v - segment.mean) * (v - segment.mean)
			if i > 0 {
				cross += (v - segment.mean) * (segment.values[i-1] - segment.mean)
			}
		}
	}
	r := 0.0
	if total > 0 {
		r = math.Max(cross/total, 0)
		// Each side loses its own mean, so a short side understates it.
		r = math.Min(r+(1+3*r)*2/float64(len(values)), serialMaxCorr)
	}
	leftWorth, rightWorth := readingsInRowWorth(len(before), r), readingsInRowWorth(len(after), r)
	p := learning.WelchTTestEffective(before, after, leftWorth, rightWorth)
	// The search is drawn to a short end whose few readings happen to agree, and
	// those say little about their own spread. So both sides must also stand apart
	// by the spread they share.
	if df := leftWorth + rightWorth - 2; df < 1 {
		p = 1
	} else if total > 0 {
		spread := total / float64(len(values)) * (df + 2) / df
		p = math.Max(p, learning.StudentTTwoSided(effect/math.Sqrt(spread*(1/leftWorth+1/rightWorth)), df))
	}
	// Zero means "not computed" to the callers, so an exact separation keeps a
	// tiny positive value.
	return math.Min(1, math.Max(p*float64(len(values)-1), 1e-300)), effect
}

func meanOf(values []float64) float64 {
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func blockMeans(values []float64, size int) []float64 {
	out := make([]float64, 0, len(values)/size)
	for i := 0; i+size <= len(values); i += size {
		out = append(out, meanOf(values[i:i+size]))
	}
	return out
}

func seriesStampAt(records []map[string]any, measure string, index int) string {
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); !ok {
			continue
		}
		if index == 0 {
			return stampOf(rec, []string{"ts", "timestamp"})
		}
		index--
	}
	return ""
}

// forecastSeriesSlice names the one series that carries the measure. Rows from
// other tables do not contribute values, so they cannot name the series.
func forecastSeriesSlice(records []map[string]any, keys []string, measure string) map[string]any {
	candidates := append([]string{"series_id"}, keys...)
	for _, key := range candidates {
		seen := map[string]bool{}
		var only string
		for _, rec := range records {
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
			val := strings.TrimSpace(asString(rec[key]))
			if val == "" {
				continue
			}
			if !seen[val] {
				seen[val] = true
				only = val
			}
			if len(seen) > 1 {
				break
			}
		}
		if len(seen) == 1 {
			return map[string]any{key: only}
		}
	}
	return nil
}

func seriesFromRecords(records []map[string]any, measure string) []float64 {
	out := make([]float64, 0, len(records))
	for _, rec := range records {
		if v, ok := measureValue(rec, measure); ok {
			out = append(out, v)
		}
	}
	return out
}

// measureValue returns the measure a row carries. A null, missing, or
// non-numeric cell is not an observation, and it is never a zero.
func measureValue(rec map[string]any, measure string) (float64, bool) {
	raw, ok := recordField(rec, measure)
	if measure == "" || !ok || raw == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(asString(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func splitTelemetry(records []map[string]any) (logs, metrics, traces []map[string]any) {
	for _, rec := range records {
		switch strings.ToLower(asString(rec["table"])) {
		case "logs", "log":
			logs = append(logs, rec)
		case "metrics", "metric", "series":
			metrics = append(metrics, rec)
		case "traces", "trace":
			traces = append(traces, rec)
		}
	}
	return logs, metrics, traces
}

func findingsFromToolResult(tool string, raw any, plan DiscoveryQueryPlan) []Pattern {
	payload := raw
	if typed, ok := raw.(discoveryResult); ok {
		payload = typed
	}
	encoded, err := json.Marshal(raw)
	if err == nil {
		var decoded any
		if json.Unmarshal(encoded, &decoded) == nil {
			payload = decoded
		}
	}
	rows := extractToolRows(payload)
	out := make([]Pattern, 0, len(rows))
	for _, row := range rows {
		slice := sliceFromToolRow(row, plan.SliceKeys)
		if !sliceHasValues(slice) {
			continue
		}
		effect := asFloatVal(row["effect"])
		if effect == 0 {
			effect = asFloatVal(row["effect_size"])
		}
		p := asFloatVal(row["p_value"])
		if p == 0 {
			p = asFloatVal(row["p_adjusted"])
		}
		support := int(asFloatVal(row["support"]))
		if support == 0 {
			support = int(asFloatVal(row["n"]))
		}
		mech := asString(row["mechanism"])
		if mech == "" || strings.HasPrefix(mech, sliceSentence) {
			// A comparison describes its slice in a sentence. That is a plain
			// difference, and it must pass the checks for one.
			mech = first(plan.Mechanism, "slice_difference")
		}
		if sig, ok := row["significant"].(bool); ok && !sig && p > learning.DefaultAlpha {
			continue
		}
		if p > 0 && p > learning.DefaultAlpha && abs(effect) == 0 {
			continue
		}
		out = append(out, Pattern{
			Mechanism: mech, Slice: slice, Support: support, PValue: p, Effect: effect,
			QueryKind: "tool", Query: tool, Measure: plan.Measure, SliceKeys: append([]string{}, plan.SliceKeys...),
			Path: discoveryPathToolScan,
		})
	}
	_ = tool
	return out
}

type discoveryResult interface{}

func extractToolRows(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := []map[string]any{}
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	case map[string]any:
		for _, key := range []string{"slices", "candidates", "findings", "result"} {
			if nested, ok := typed[key]; ok {
				if rows := extractToolRows(nested); len(rows) > 0 {
					return rows
				}
			}
		}
		if _, ok := typed["slice"]; ok {
			return []map[string]any{typed}
		}
	}
	return nil
}

func sliceFromToolRow(row map[string]any, keys []string) map[string]any {
	slice := map[string]any{}
	switch typed := row["slice"].(type) {
	case map[string]any:
		if dims, ok := typed["dimensions"].(map[string]any); ok {
			for k, v := range dims {
				slice[k] = v
			}
		} else {
			for k, v := range typed {
				if k == "label" || k == "dimensions" {
					continue
				}
				slice[k] = v
			}
		}
	}
	if len(slice) == 0 {
		for _, key := range keys {
			if v, ok := row[key]; ok {
				slice[key] = v
			}
		}
	}
	return slice
}

func filterDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) []Pattern {
	scored := scoreDiscoveryFindings(found, records, plan)
	kept := make([]Pattern, 0, len(scored))
	seen := map[string]bool{}
	for _, hit := range scored {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		key := hit.Mechanism + "|" + hit.Measure + "|" + fmt.Sprint(hit.Slice) + "|" + hit.Basis.identity()
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, hit)
	}
	return capDiscoveryFindings(kept)
}

func capDiscoveryFindings(found []Pattern) []Pattern {
	sort.SliceStable(found, func(i, j int) bool {
		si, sj := len(found[i].Slice), len(found[j].Slice)
		if si != sj {
			return si > sj
		}
		if abs(found[i].Effect) == abs(found[j].Effect) {
			return found[i].Mechanism < found[j].Mechanism
		}
		return abs(found[i].Effect) > abs(found[j].Effect)
	})
	// A bare one-column slice is often a generic one, so those have a lower cap
	// of their own and do not compete with narrower slices.
	perMech := map[string]int{}
	out := make([]Pattern, 0, len(found))
	for _, hit := range found {
		key, limit := hit.Mechanism, discoveryFindingCap
		if len(hit.Slice) <= 1 {
			key, limit = hit.Mechanism+"|generic", discoveryGenericCap
		}
		if perMech[key] >= limit {
			continue
		}
		perMech[key]++
		out = append(out, hit)
	}
	return out
}

// VerifyDiscoveryFindings keeps a finding only when Benjamini-Yekutieli and
// e-BH both reject it and the slice clears the effect-size floor. The
// Benjamini-Yekutieli step is the one that controls false discoveries: it counts
// every comparison in plan.HypothesesTested, not only the ones that got this far.
// e-BH is a second filter on the ideas that did. An empty
// result is a valid answer: nothing survived.
func VerifyDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) []Pattern {
	kept, _ := verifyDiscoveryFindings(found, records, plan)
	return kept
}

// onePerProblem keeps the strongest of several findings with the same name for the
// same slice, compared the same way. An agent often measures one problem twice.
func onePerProblem(found []Pattern) []Pattern {
	best := map[string]int{}
	out := []Pattern{}
	for _, hit := range found {
		if hit.Basis == nil {
			out = append(out, hit)
			continue
		}
		key := hit.Mechanism + "|" + fmt.Sprint(hit.Slice) + "|" + fmt.Sprint(hit.Basis.Past)
		at, seen := best[key]
		switch {
		case !seen:
			best[key] = len(out)
			out = append(out, hit)
		case hit.PValue < out[at].PValue:
			out[at] = hit
		}
	}
	kept := out[:0:0]
	for i, hit := range out {
		if !slices.ContainsFunc(out, func(other Pattern) bool { return sameReadings(hit, other) && len(other.Slice) < len(hit.Slice) }) {
			kept = append(kept, out[i])
		}
	}
	return kept
}

// sameReadings reports whether two findings with the same name rest on the very same
// rows, so that the columns only one of them names add nothing, such as the reason
// that the values query already filters on.
func sameReadings(a, b Pattern) bool {
	return a.Basis != nil && b.Basis != nil && a.Basis.Past == b.Basis.Past && a.Mechanism == b.Mechanism && a.Measure == b.Measure &&
		a.Support == b.Support && a.PValue == b.PValue && a.Effect == b.Effect && sliceContains(a.Slice, b.Slice)
}

// RejectedFinding is a candidate the verification gates dropped, with the reason.
type RejectedFinding struct {
	Hit     Pattern
	Reasons []string
}

func verifyDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) ([]Pattern, []RejectedFinding) {
	if len(found) == 0 {
		return found, nil
	}
	found = scoreDiscoveryFindings(found, records, plan)
	raw := make([]float64, len(found))
	for i, hit := range found {
		raw[i] = learning.ClampPValue(hit.PValue)
	}
	adjusted := learning.AdjustPValuesInFamily(raw, "benjamini_yekutieli", plan.HypothesesTested)
	ebh := learning.EBHFromP(raw, learning.DefaultAlpha)
	out := make([]Pattern, 0, len(found))
	var rejected []RejectedFinding
	drop := func(hit Pattern, reason string) {
		rejected = append(rejected, RejectedFinding{Hit: hit, Reasons: []string{reason}})
	}
	for i, hit := range found {
		if adjusted[i] > learning.DefaultAlpha || !ebh[i] {
			drop(hit, "the finding did not pass the false-discovery gates")
			continue
		}
		if !DiscoveryEffectPasses(hit, records, first(hit.Measure, plan.Measure)) {
			drop(hit, "the finding did not clear the effect-size floor")
			continue
		}
		hit.EventOver = endedEvent(hit, hit.over(records), first(hit.Measure, plan.Measure), plan.TimeFields...)
		if hit.EventOver && changeKind(hit.Mechanism) == "level" {
			// The slice went back to normal, so its level did not shift.
			drop(hit, "the slice went back to normal, so its level did not shift")
			continue
		}
		verdict := VerifyFinding(hit, records, plan)
		hit.Checks = verdict.Checks
		if !verdict.Passed {
			rejected = append(rejected, RejectedFinding{Hit: hit, Reasons: verdict.Reasons})
			continue
		}
		out = append(out, hit)
	}
	// Pieces of one pattern go first, so they cannot use up the cap.
	// A value that an agent computed is not in the rows, so the steps that compare
	// findings row by row leave it alone.
	plain, computed := []Pattern{}, []Pattern{}
	for _, hit := range dropRedundantSlices(oneNamePerChange(out, records, plan.Measure), records, plan.Measure, plan.TimeFields...) {
		if hit.Basis == nil {
			plain = append(plain, hit)
		} else {
			computed = append(computed, hit)
		}
	}
	plain = dropShadows(plain, records, plan.Measure, plan.SliceKeys, plan.TimeFields...)
	return capDiscoveryFindings(append(plain, computed...)), rejected
}

func (l *Loop) recordRejectedFindings(rejected []RejectedFinding) {
	if l == nil || l.Host == nil {
		return
	}
	for _, item := range rejected {
		l.Host.RecordEvent("discovery_verification_blocked", map[string]any{
			"mechanism": item.Hit.Mechanism, "slice": item.Hit.Slice, "reasons": item.Reasons,
		})
	}
}

// DiscoveryEffectPasses applies the effect-size floor. A level shift is checked
// on the series before and after the change, and a slice with fewer than two
// comparison rows is underpowered rather than passed.
func DiscoveryEffectPasses(hit Pattern, records []map[string]any, measure string) bool {
	if testedSeriesChange(hit) && hit.Mechanism != "regime_shift" {
		// A climb or a change in swings is not a step, so the test for a step
		// would reject it.
		return true
	}
	records = hit.over(records)
	if hit.LevelShift {
		return levelShiftEffectPasses(hit, records, measure)
	}
	in, rest := splitMeasure(hit, records, measure)
	if len(in) < 2 {
		return false
	}
	if len(rest) < 2 {
		// No comparison rows: the slice is a series, so require a change over time.
		return levelShiftEffectPasses(hit, records, measure)
	}
	return learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) || farOutside(hit, records, measure)
}

// testedSeriesChange reports whether seriesChanges found this change. It has then
// already been tested for its own shape on these rows.
func testedSeriesChange(hit Pattern) bool {
	return hit.LevelShift && hit.QueryKind == "tool" && changeKind(hit.Mechanism) != ""
}

func levelShiftEffectPasses(hit Pattern, records []map[string]any, measure string) bool {
	values := sliceSeriesValues(hit, records, measure)
	if len(values) < 4 {
		return false
	}
	index := levelShiftIndex(hit, records, measure, values)
	minSide := 2
	if len(values) >= 20 {
		minSide = len(values) / 10
		if minSide < 2 {
			minSide = 2
		}
	}
	if index < minSide || index > len(values)-minSide {
		return false
	}
	before, after := values[:index], values[index:]
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return false
	}
	// The split search tries every position. The p-value already pays for that
	// search, so a best gap on noise does not pass.
	if p, _ := levelShiftTest(values, index); p > learning.DefaultAlpha {
		return false
	}
	effect := math.Abs(meanOf(after) - meanOf(before))
	spread := seriesSpread(append(append([]float64{}, before...), after...))
	if spread < 1e-9 {
		scale := math.Abs(meanOf(values))
		if scale < 1 {
			scale = 1
		}
		return effect+1e-12 >= 0.1*scale
	}
	// Cliff's delta can pass a tiny shift on a short noisy series. Require the
	// mean change to clear the same practical floor as Cohen's d.
	return effect+1e-12 >= learning.DefaultEffectD*spread
}

func seriesSpread(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	mean := meanOf(values)
	total := 0.0
	for _, v := range values {
		total += (v - mean) * (v - mean)
	}
	return math.Sqrt(total / float64(len(values)-1))
}

func sliceSeriesValues(hit Pattern, records []map[string]any, measure string) []float64 {
	var values []float64
	for _, rec := range records {
		if len(hit.Slice) > 0 && !SliceMatches(hit.Slice, rec) {
			continue
		}
		if v, ok := measureValue(rec, measure); ok {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		return seriesFromRecords(records, measure)
	}
	return values
}

func levelShiftIndex(hit Pattern, records []map[string]any, measure string, values []float64) int {
	if hit.Onset != "" {
		seen := 0
		var matches []int
		for _, rec := range records {
			if len(hit.Slice) > 0 && !SliceMatches(hit.Slice, rec) {
				continue
			}
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
			stamp := asString(rec["ts"])
			if stamp == "" {
				stamp = asString(rec["timestamp"])
			}
			if stamp == hit.Onset {
				matches = append(matches, seen)
			}
			seen++
		}
		if len(matches) == 1 {
			return matches[0]
		}
		if len(matches) > 1 {
			best, bestGap := matches[0], -1.0
			for _, idx := range matches {
				if idx < 2 || idx > len(values)-2 {
					continue
				}
				gap := math.Abs(meanOf(values[idx:]) - meanOf(values[:idx]))
				if gap > bestGap {
					best, bestGap = idx, gap
				}
			}
			return best
		}
	}
	minSide := 2
	if len(values) >= 20 {
		minSide = len(values) / 10
		if minSide < 2 {
			minSide = 2
		}
	}
	// The gap counts for more when both sides are long. Otherwise a few odd readings
	// at one end, such as orders that have no result yet, hide the real change.
	bestIdx, bestGap := 0, -1.0
	for i := minSide; i <= len(values)-minSide; i++ {
		gap := math.Abs(meanOf(values[i:])-meanOf(values[:i])) * math.Sqrt(float64(i*(len(values)-i)))
		if gap > bestGap {
			bestGap, bestIdx = gap, i
		}
	}
	return bestIdx
}

func splitMeasure(hit Pattern, records []map[string]any, measure string) ([]float64, []float64) {
	in, rest := []float64{}, []float64{}
	for _, rec := range records {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		if SliceMatches(hit.Slice, rec) {
			in = append(in, val)
		} else {
			rest = append(rest, val)
		}
	}
	return in, rest
}

func (l *Loop) criticDiscoveryFindings(ctx context.Context, d model.Domain, req Request, found []Pattern, scanNotes []map[string]any, signals []DiscoverySignal, mechanisms []string) []Pattern {
	kept := make([]Pattern, 0, len(found))
	for _, hit := range found {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		kept = append(kept, hit)
	}
	if len(kept) == 0 {
		return kept
	}
	// A model that grades its own answer blocks correct names about as often as
	// wrong ones, so the second opinion needs a steward that is a different model.
	var provider, worker providers.Provider
	if l != nil && l.Host != nil {
		provider = l.Host.StewardProvider()
		worker = l.Host.WorkerProvider()
	}
	if provider == nil || provider.Name() == "offline" || providers.ModelOf(provider) == providers.ModelOf(worker) {
		return kept
	}
	resp, err := budgetedComplete(ctx, provider, safeDiscoveryRequest(providers.Request{
		Purpose:             discoveryCriticPurpose,
		Instructions:        `Check the mechanism named for each finding. The engine already measured the slice, effect, and p-value, so do not judge those. A mechanism that is missing from the pack list is not a reason to drop it. Block a finding only when the signals contradict its mechanism, such as a rise named as a drop, and give the evidence. When the signals leave the name open, list it under unsure with what is missing. Return JSON {"blocked": [{"id": "F1", "reason": "..."}], "unsure": [{"id": "F2", "reason": "..."}]}, with empty lists when every name fits.`,
		Snapshot:            map[string]any{"question": req.Question, "findings": patternsToCritic(kept), "scan": scanNotes, "signals": signalMaps(signals), "mechanisms": mechanisms},
		MaxTokens:           2048,
		SkipTruncationRetry: true,
		Temperature:         req.Temperature,
		TemperatureSet:      req.TemperatureSet || req.Temperature != nil,
		Seed:                req.Seed,
	}), req.Budget)
	if err != nil || resp.Parsed == nil {
		return kept
	}
	// A doubt is no proof. It stays with the finding, where people can read it.
	for id, reason := range criticBlockedReasons(resp.Parsed["unsure"]) {
		for i := range kept {
			if id == criticID(i) {
				kept[i].Checks = append(append([]FindingCheck{}, kept[i].Checks...), FindingCheck{Name: "critic_doubt", Passed: true, Reason: reason})
			}
		}
	}
	blocked := criticBlockedReasons(resp.Parsed["blocked"])
	if len(blocked) == 0 {
		return kept
	}
	out := make([]Pattern, 0, len(kept))
	for i, hit := range kept {
		key := hit.Mechanism + "|" + hit.Measure + "|" + fmt.Sprint(hit.Slice)
		reason := first(blocked[criticID(i)], first(blocked[key], blocked[hit.Mechanism]))
		if reason == "" {
			out = append(out, hit)
			continue
		}
		if l != nil && l.Host != nil {
			l.Host.RecordEvent("discovery_critic_blocked", map[string]any{
				"mechanism": hit.Mechanism, "slice": hit.Slice, "reason": reason,
			})
		}
	}
	return out
}

func criticBlockedReasons(raw any) map[string]string {
	out := map[string]string{}
	switch items := raw.(type) {
	case []any:
		for _, item := range items {
			switch typed := item.(type) {
			case string:
				// An id with no reason is not evidence. Keep the finding.
				continue
			case map[string]any:
				id := strings.TrimSpace(asString(typed["id"]))
				reason := strings.TrimSpace(asString(typed["reason"]))
				if id == "" || reason == "" {
					continue
				}
				out[id] = reason
			}
		}
	case []string:
		// A bare id is not a reason. The critic may reject only with evidence.
		_ = items
	}
	return out
}

func criticID(i int) string { return fmt.Sprintf("F%d", i+1) }

func patternsToCritic(found []Pattern) []map[string]any {
	out := make([]map[string]any, 0, len(found))
	for i, hit := range found {
		out = append(out, map[string]any{"id": criticID(i), "measure": hit.Measure, "mechanism": hit.Mechanism, "slice": hit.Slice, "p_value": hit.PValue, "effect": hit.Effect, "support": hit.Support, "path": hit.Path})
	}
	return out
}

func sliceHasValues(slice map[string]any) bool {
	if len(slice) == 0 {
		return false
	}
	for _, v := range slice {
		if strings.TrimSpace(asString(v)) == "" {
			return false
		}
	}
	return true
}

func hasSliceFindings(found []Pattern) bool {
	for _, hit := range found {
		if sliceHasValues(hit.Slice) {
			return true
		}
	}
	return false
}

func PlanHasQuery(plan DiscoveryQueryPlan) bool {
	return strings.TrimSpace(plan.Starlark) != "" || strings.TrimSpace(plan.SQL) != ""
}

func findingsFromModelResponse(resp providers.Response, plan DiscoveryQueryPlan) []Pattern {
	src := discoveryResponseMap(resp)
	if src == nil {
		return nil
	}
	if nested, ok := src["findings"]; ok {
		return parseDiscoveryFindings(nested, plan)
	}
	return nil
}

func emptyPlanReason(resp providers.Response) string {
	if truncatedAnswer(resp) {
		return "truncated"
	}
	if strings.TrimSpace(resp.Text) == "" && resp.Parsed == nil {
		return "empty_response"
	}
	if resp.Parsed == nil {
		return "unparseable"
	}
	if _, ok := resp.Parsed["answer"]; ok && !PlanHasQuery(parseDiscoveryPlan(resp, DiscoveryQueryPlan{})) {
		return "nested_plan"
	}
	return "no_plan_fields"
}

func toolNames(tools []providers.ToolDef) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Function.Name)
	}
	return out
}

func summarizeToolResult(raw any) any {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Sprint(raw)
	}
	if len(encoded) > 4000 {
		return string(encoded[:4000])
	}
	var decoded any
	if json.Unmarshal(encoded, &decoded) == nil {
		return decoded
	}
	return string(encoded)
}
