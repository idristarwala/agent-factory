package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
)

// scoresOn returns the evaluation events of a span, by name.
func scoresOn(span tracetest.SpanStub) map[string]float64 {
	out := map[string]float64{}
	for _, event := range span.Events {
		if event.Name != "gen_ai.evaluation.result" {
			continue
		}
		value, _ := obstest.Value(event.Attributes, "gen_ai.evaluation.score.value").(float64)
		out[fmt.Sprint(obstest.Value(event.Attributes, "gen_ai.evaluation.name"))] = value
	}
	return out
}

func inTrace(spans []tracetest.SpanStub, traceID string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, span := range spans {
		if span.SpanContext.TraceID().String() == traceID {
			out = append(out, span)
		}
	}
	return out
}

func TestPastCaseScoresReachTheTraceOfEachReplayWithoutTheAnswer(t *testing.T) {
	t.Setenv("AGENT_FACTORY_TRACE_CONTENT", "true")
	recorder := obstest.Record(t)
	f := openFactory(t)
	d := define(t, f)
	const secret = "held-back-answer"
	run, err := f.EvaluateLabeledCases(d.ID, "", "", "offline", []engine.LabeledCase{
		{ID: "one", ItemID: "one", Expected: secret}, {ID: "two", ItemID: "two", Expected: secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := run.Scorecard["cases"].([]map[string]any)
	traces := map[string]bool{}
	for _, row := range rows {
		id := fmt.Sprint(row["trace_id"])
		traces[id] = true
		found := inTrace(recorder.Named("case.score"), id)
		if len(found) != 1 {
			t.Fatalf("case %v has %d score spans in trace %s", row["id"], len(found), id)
		}
		if score, ok := scoresOn(found[0])["exact_match"]; !ok || score != 0 {
			t.Errorf("scores %v", scoresOn(found[0]))
		}
		if len(inTrace(recorder.Named("case.propose"), id)) != 1 {
			t.Errorf("trace %s does not hold the replay", id)
		}
	}
	whole := recorder.Named("eval.run")
	if len(traces) != 2 || len(whole) != 1 {
		t.Fatalf("%d case traces and %d eval spans", len(traces), len(whole))
	}
	if run.Scorecard["trace_id"] != whole[0].SpanContext.TraceID().String() || len(scoresOn(whole[0])) != 5 {
		t.Errorf("run trace %v, scores %v", run.Scorecard["trace_id"], scoresOn(whole[0]))
	}
	for _, span := range recorder.Spans() {
		if strings.Contains(fmt.Sprintf("%+v %+v", span.Attributes, span.Events), secret) {
			t.Errorf("span %s holds the known answer", span.Name)
		}
	}
}

func TestBenchmarkResultsReachTheTracesOfTheirCases(t *testing.T) {
	recorder := obstest.Record(t)
	f := openFactory(t)
	d := define(t, f)
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordBaselineRun(map[string]any{
		"domain_id": d.ID, "recall": 0.5,
		"cases": []any{map[string]any{"case_id": c.ID, "recall": 0.75, "fdr": 0.1, "cost_per_finding": 0.02, "label": "held-back-answer"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.RecordFDRGate([]engine.FDRTrial{
		{DomainID: d.ID, Kind: "planted", CaseIDs: []string{c.ID, c.ID, "case-of-someone-else"}, Confirmed: 4, FalseDiscoveries: 1, TrueHits: 3, Planted: 6, CostUSD: 2},
	}); err != nil {
		t.Fatal(err)
	}
	found := recorder.Named("benchmark.score")
	if len(found) != 2 {
		t.Fatalf("%d score spans", len(found))
	}
	want := []map[string]float64{
		{"recall": 0.75, "false_discovery_rate": 0.1, "cost_per_finding_usd": 0.02},
		{"recall": 0.5, "false_discovery_rate": 0.25, "cost_per_finding_usd": 0.5},
	}
	for i, span := range found {
		if span.SpanContext.TraceID().String() != c.TraceID {
			t.Errorf("span %d is in trace %s, not %s", i, span.SpanContext.TraceID(), c.TraceID)
		}
		if got := scoresOn(span); fmt.Sprint(got) != fmt.Sprint(want[i]) {
			t.Errorf("scores %v, want %v", got, want[i])
		}
		if strings.Contains(fmt.Sprintf("%+v %+v", span.Attributes, span.Events), "held-back") {
			t.Error("the label of a case is on its trace")
		}
	}
	if runs := recorder.Named("benchmark.run"); len(runs) != 2 || scoresOn(runs[0])["recall"] != 0.5 {
		t.Errorf("benchmark runs %v", runs)
	}
}
