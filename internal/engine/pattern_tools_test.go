package engine

import (
	"encoding/json"
	"strings"
	"testing"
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
	tooLong := make([]any, patternMaxPoints+1)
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
