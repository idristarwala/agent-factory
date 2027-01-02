package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/worklimit"
)

func TestPatternToolsDeterministicAndBounded(t *testing.T) {
	values := make([]any, 96)
	for i := 0; i < 96; i++ {
		season := 1.0
		if i%24 >= 12 {
			season = -1.0
		}
		values[i] = 10 + season
	}
	values[40] = 40.0
	a, err := decomposeSeries(map[string]any{"values": values, "period": 24})
	if err != nil {
		t.Fatal(err)
	}
	b, err := decomposeSeries(map[string]any{"values": values, "period": 24})
	if err != nil {
		t.Fatal(err)
	}
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	if string(left) != string(right) {
		t.Fatalf("decompose not deterministic")
	}
	empty, err := decomposeSeries(map[string]any{"values": []any{}})
	if err != nil || empty["n"] != 0 {
		t.Fatalf("empty decompose: %v %#v", err, empty)
	}
	if _, err := decomposeSeries(map[string]any{"values": "bad"}); err == nil {
		t.Fatal("expected malformed series error")
	}
	tooLong := make([]any, worklimit.DefaultPoints+1)
	if _, err := decomposeSeries(map[string]any{"values": tooLong}); err == nil {
		t.Fatal("expected oversized series error")
	}
	scored, err := scoreAnomalies(map[string]any{"values": values, "period": 24})
	if err != nil {
		t.Fatal(err)
	}
	if scored["n"] != 96 {
		t.Fatalf("score n=%v", scored["n"])
	}
	if scored["method"] != "mstl_rolling_residual_mad" {
		t.Fatalf("method=%v", scored["method"])
	}
	scores, _ := scored["scores"].([]float64)
	if len(scores) != 96 {
		t.Fatalf("expected full-series scores, got %d", len(scores))
	}
}

func TestSliceDrilldownSignificanceAndNull(t *testing.T) {
	records := make([]map[string]any, 0, 80)
	for i := 0; i < 40; i++ {
		records = append(records, map[string]any{"store_id": "S1", "late": 1, "mechanism": "hidden"})
		records = append(records, map[string]any{"store_id": "S2", "late": 0})
	}
	got, err := sliceDrilldown(map[string]any{"records": records, "group_by": []any{"store_id"}, "outcome": "late", "positive": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if got["significant"].(int) < 1 {
		t.Fatalf("expected a significant slice: %#v", got)
	}
	raw, _ := json.Marshal(got)
	if containsForbidden(string(raw)) {
		t.Fatalf("drilldown leaked labels: %s", raw)
	}
	null := make([]map[string]any, 0, 80)
	for i := 0; i < 80; i++ {
		store := "S1"
		if i%2 == 1 {
			store = "S2"
		}
		null = append(null, map[string]any{"store_id": store, "late": i % 4 / 2})
	}
	quiet, err := sliceDrilldown(map[string]any{"records": null, "group_by": []any{"store_id"}, "outcome": "late", "positive": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if quiet["significant"].(int) != 0 {
		t.Fatalf("null control reported a significant slice: %#v", quiet)
	}
	if _, err := sliceDrilldown(map[string]any{"records": []any{}, "group_by": []any{"store_id"}}); err == nil {
		t.Fatal("expected missing outcome error")
	}
}

func TestCorrelateLogsTracesHonorsOffsets(t *testing.T) {
	logs := []map[string]any{{"ts": "2026-03-01T10:00:00Z", "service_node": "checkout"}}
	metrics := []map[string]any{{"ts": "2026-03-01T08:00:00Z", "service_node": "checkout"}}
	traces := []map[string]any{{"ts": "2026-03-01T06:00:00Z", "service_node": "checkout"}}
	got, err := correlateLogsTraces(map[string]any{
		"logs": logs, "metrics": metrics, "traces": traces,
		"window_seconds": 120, "log_offset_hours": -2, "trace_offset_hours": 2,
		"entity_field": "service_node",
	})
	if err != nil {
		t.Fatal(err)
	}
	bursts := got["bursts"].([]map[string]any)
	if len(bursts) == 0 {
		t.Fatalf("expected aligned burst, got %#v", got)
	}
	if bursts[0]["candidate_upstream"] != "checkout" {
		t.Fatalf("upstream=%v", bursts[0]["candidate_upstream"])
	}
	again, _ := correlateLogsTraces(map[string]any{
		"logs": logs, "metrics": metrics, "traces": traces,
		"window_seconds": 120, "log_offset_hours": -2, "trace_offset_hours": 2,
		"entity_field": "service_node",
	})
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(again)
	if string(a) != string(b) {
		t.Fatal("correlation not deterministic")
	}
}

func TestPatternMCPListsTools(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range patternMCPTools() {
		names[tool["name"].(string)] = true
	}
	for _, want := range []string{toolDecomposeSeries, toolScoreAnomalies, toolSliceDrilldown, toolCorrelateLogs, toolDetectChangepoint, toolScoreSubsequence, toolLocalizeRCA, toolDiscoverCausal, toolEstimateCausal} {
		if !names[want] {
			t.Fatalf("missing MCP tool %s", want)
		}
	}
}

func containsForbidden(text string) bool {
	for key := range forbiddenPatternKeys {
		if key == "label" || key == "labels" {
			continue
		}
		if strings.Contains(text, `"`+key+`"`) {
			return true
		}
	}
	return false
}

func TestCausalToolsRefuseUnusableSeries(t *testing.T) {
	numbers := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = float64(i * 7 % 13)
		}
		return out
	}
	rows := func(n int, bad any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{"a": float64(i % 5), "b": float64(i % 3)}
		}
		out[1].(map[string]any)["b"] = bad
		return out
	}
	many := map[string]any{}
	for i := 0; i < 25; i++ {
		many[fmt.Sprintf("v%d", i)] = numbers(30)
	}
	for name, args := range map[string]map[string]any{
		"missing value": {"records": rows(30, nil), "columns": []any{"a", "b"}},
		"unknown value": {"records": rows(30, "unknown"), "columns": []any{"a", "b"}},
		"NaN value":     {"records": rows(30, "NaN"), "columns": []any{"a", "b"}},
		"NaN series":    {"series": map[string]any{"a": []any{"NaN", 1.0}, "b": []any{1.0, 2.0}}},
		"too many rows": {"records": rows(worklimit.DefaultRecords+1, 1.0), "columns": []any{"a", "b"}},
		"too many vars": {"series": many},
		"only labels":   {"series": map[string]any{"mechanism": numbers(30), "ground_truth": numbers(30)}},
	} {
		if got, err := discoverCausalGraph(args); err == nil {
			t.Errorf("%s was accepted: %v", name, got)
		}
	}
	got, err := discoverCausalGraph(map[string]any{"series": map[string]any{"a": numbers(30), "b": numbers(30), "ground_truth": numbers(30)}})
	if err != nil {
		t.Fatal(err)
	}
	if nodes := fmt.Sprint(got["nodes"]); nodes != "[a b]" {
		t.Fatalf("label column reached the graph: %s", nodes)
	}
}

// Large panels need more than the defaults. Raising the limits must process every
// row, and input over the new limit is still refused rather than cut short.
func TestPatternToolsProcessLargePanelsWhenConfigured(t *testing.T) {
	const points = 12000
	values := make([]float64, points)
	for i := range values {
		values[i] = float64(i % 7)
	}
	values[points-10] = 500
	if _, err := scoreAnomalies(map[string]any{"values": values}); err == nil || !strings.Contains(err.Error(), worklimit.PointsEnv) {
		t.Fatalf("the default limit must name its setting: %v", err)
	}
	t.Setenv(worklimit.PointsEnv, "12000")
	scored, err := scoreAnomalies(map[string]any{"values": values})
	if err != nil {
		t.Fatal(err)
	}
	if scores := scored["scores"].([]float64); len(scores) != points || scores[points-10] < 3.5 {
		t.Fatalf("scored %d points, last spike %v", len(scores), scores[len(scores)-10])
	}
	if _, err := scoreAnomalies(map[string]any{"values": append(values, 1)}); err == nil {
		t.Fatal("one point over the configured limit must be refused")
	}

	t.Setenv(worklimit.RecordsEnv, "130000")
	records := make([]map[string]any, 130000)
	for i := range records {
		records[i] = map[string]any{"store": fmt.Sprintf("s%d", i%4), "late": i%4 == 3}
	}
	got, err := sliceDrilldown(map[string]any{"records": records, "group_by": []any{"store"}, "outcome": "late"})
	if err != nil {
		t.Fatal(err)
	}
	if got["n"] != len(records) || got["truncated"] != nil {
		t.Fatalf("n=%v truncated=%v", got["n"], got["truncated"])
	}
}

func TestCausalToolsReadMoreThan20000Records(t *testing.T) {
	records := make([]map[string]any, 25000)
	for i := range records {
		promo := float64((i * 7919) % 101 % 2)
		records[i] = map[string]any{"promo": promo, "sales": 3*promo + float64(i%5)}
	}
	got, err := estimateCausalEffect(map[string]any{"records": records, "columns": []any{"promo", "sales"}, "treatment": "promo", "outcome": "sales", "lag": 0})
	if err != nil {
		t.Fatal(err)
	}
	if got["n"] != len(records) {
		t.Fatalf("n=%v", got["n"])
	}
	if _, err := discoverCausalGraph(map[string]any{"records": records, "columns": []any{"promo", "sales"}}); err != nil {
		t.Fatal(err)
	}
}

func TestPatternToolsCheckTheWorkBudget(t *testing.T) {
	values := make([]float64, 2000)
	t.Setenv(worklimit.OperationsEnv, "1000000")
	for name, run := range map[string]func() error{
		"subsequences": func() error { _, err := scoreSubsequencesTool(map[string]any{"values": values}); return err },
		"changepoints": func() error { _, err := detectChangepointsTool(map[string]any{"values": values}); return err },
		"anomalies":    func() error { _, err := scoreAnomalies(map[string]any{"values": values}); return err },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), worklimit.OperationsEnv) {
			t.Fatalf("%s: err=%v", name, err)
		}
	}
	t.Setenv(worklimit.OperationsEnv, "none")
	if _, err := detectChangepointsTool(map[string]any{"values": values}); err == nil {
		t.Fatal("a bad setting must be reported")
	}
}

func TestPatternToolsSayWhenTheyReturnFewerRows(t *testing.T) {
	var records []map[string]any
	for i := 0; i < 400; i++ {
		records = append(records, map[string]any{"sku": fmt.Sprintf("k%d", i%80), "late": i%80 < 70})
	}
	got, err := sliceDrilldown(map[string]any{"records": records, "group_by": []any{"sku"}, "outcome": "late"})
	if err != nil {
		t.Fatal(err)
	}
	if got["truncated"] != true || got["total_slices"] != 80 || len(got["slices"].([]map[string]any)) != worklimit.DefaultOutputRows {
		t.Fatalf("truncated=%v total=%v", got["truncated"], got["total_slices"])
	}
	t.Setenv(worklimit.OutputRowsEnv, "80")
	got, err = sliceDrilldown(map[string]any{"records": records, "group_by": []any{"sku"}, "outcome": "late"})
	if err != nil || got["truncated"] != nil || len(got["slices"].([]map[string]any)) != 80 {
		t.Fatalf("configured rows: %v %v", got["truncated"], err)
	}
}
