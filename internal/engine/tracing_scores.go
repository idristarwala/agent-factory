package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Scores are written to a trace after the work is graded, and only as numbers.
// The known answer never goes on a span, and no agent reads a trace.

// benchmarkScores are the result names that reach a trace, by the keys that a
// recorded run may use. Anything else in the run stays out.
var benchmarkScores = []struct {
	name string
	keys []string
}{
	{"recall", []string{"recall"}},
	{"precision", []string{"precision"}},
	{"accuracy", []string{"accuracy"}},
	{"false_discovery_rate", []string{"false_discovery_rate", "fdr"}},
	{"cost_per_finding_usd", []string{"cost_per_finding_usd", "cost_per_finding", "cost_per_confirmed_finding"}},
}

func scoresIn(row map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, score := range benchmarkScores {
		for _, key := range score.keys {
			if value, ok := numberValue(row[key]); ok {
				out[score.name] = value
				break
			}
		}
	}
	return out
}

func numberValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

func writeScores(span *obs.Span, scores map[string]float64) {
	for _, score := range benchmarkScores {
		if value, ok := scores[score.name]; ok {
			obs.Score(span, "benchmark", score.name, value, "")
		}
	}
}

// traceCaseScore puts the grade of one past case on the trace of its replay.
func (f *Factory) traceCaseScore(runID string, row map[string]any) {
	_, span := f.step(asString(row["case_id"]), "case.score", obs.WithAttrs("agent_factory.eval.run_id", runID))
	defer span.End()
	obs.Score(span, "past_cases", "exact_match", row["exact_match"], "")
	for _, key := range []string{"score", "closeness"} {
		if value, ok := numberValue(row[key]); ok {
			obs.Score(span, "past_cases", key, value, "")
		}
	}
}

func traceEvalRun(span *obs.Span, run model.EvalRun) {
	span.Set("agent_factory.eval.run_id", run.ID)
	for _, score := range []struct{ name, key string }{
		{"exact_match_rate", "exact_match_rate"},
		{"field_accuracy", "field_level_accuracy"},
		{"precision", "precision_intervention"},
		{"recall", "recall_intervention"},
		{"false_positive_rate", "false_positive_rate"},
	} {
		if value, ok := numberValue(run.Scorecard[score.key]); ok {
			obs.Score(span, "past_cases", score.name, value, "")
		}
	}
}

// traceBaseline records a benchmark run, and the result of each of its cases on
// the trace of that case.
func (f *Factory) traceBaseline(run store.ProveItRun) {
	_, span := obs.StartStep(obs.WithDomain(f.gradedContext(), run.DomainID), "benchmark.run", benchmarkAttrs(run))
	defer span.End()
	writeScores(span, scoresIn(run.Body))
	rows, _ := run.Body["cases"].([]any)
	for _, item := range rows {
		if row, ok := item.(map[string]any); ok {
			f.scoreTraces(run, traceRefs{
				cases: []string{asString(row["case_id"])}, investigation: asString(row["investigation_id"]), trace: asString(row["trace_id"]),
			}, scoresIn(row))
		}
	}
}

func (f *Factory) traceTrials(run store.ProveItRun, report FDRGateReport, trials []FDRTrial) {
	_, span := obs.StartStep(f.gradedContext(), "benchmark.run", benchmarkAttrs(run))
	defer span.End()
	writeScores(span, map[string]float64{"recall": report.PooledRecall, "false_discovery_rate": report.PooledFDR})
	obs.Score(span, "benchmark", "gate_passed", report.Passed, run.Status)
	for _, trial := range trials {
		scores := map[string]float64{"false_discovery_rate": falseDiscoveryProportion(trial)}
		if trial.Planted > 0 {
			scores["recall"] = float64(trial.TrueHits) / float64(trial.Planted)
		}
		if trial.CostUSD > 0 && trial.Confirmed > 0 {
			scores["cost_per_finding_usd"] = trial.CostUSD / float64(trial.Confirmed)
		}
		f.scoreTraces(run, traceRefs{cases: trial.CaseIDs, investigation: trial.InvestigationID, trace: trial.TraceID}, scores)
	}
}

func benchmarkAttrs(run store.ProveItRun) obs.StartOption {
	return obs.WithAttrs("agent_factory.benchmark.run_id", run.ID, "agent_factory.benchmark.kind", run.Kind)
}

// traceRefs names the work that a benchmark result is about.
type traceRefs struct {
	cases         []string
	investigation string
	trace         string
}

// scoreTraces writes scores to each distinct trace in refs. A case or an
// investigation that this tenant does not have is skipped.
func (f *Factory) scoreTraces(run store.ProveItRun, refs traceRefs, scores map[string]float64) {
	if len(scores) == 0 {
		return
	}
	written := map[string]bool{"": true}
	write := func(traceID, caseID string) {
		if written[traceID] {
			return
		}
		written[traceID] = true
		ctx := obs.NewRoot(f.gradedContext(), traceID)
		if caseID != "" {
			ctx = obs.WithoutContent(f.callContext(caseID))
		}
		_, span := obs.StartStep(ctx, "benchmark.score", benchmarkAttrs(run))
		writeScores(span, scores)
		span.End()
	}
	for _, id := range refs.cases {
		if c, err := f.getCase(id); id != "" && err == nil {
			write(f.runtimeRunner().CaseTraceID(c), c.ID)
		}
	}
	if refs.investigation != "" {
		if found, err := f.getInvestigation(refs.investigation); err == nil {
			write(found.TraceID, "")
		}
	}
	if id := strings.ToLower(strings.TrimSpace(refs.trace)); obs.ValidTraceID(id) {
		write(id, "")
	}
}
