package lessons

import "testing"

func TestReplayScoresWhatTheLessonChanged(t *testing.T) {
	fields := []any{
		map[string]any{"name": "forecast", "value": 100.0, "reason": "model"},
		map[string]any{"name": "unit", "value": "kwh"},
	}
	before := map[string]any{"forecast": 100.0, "unit": "kwh"}
	got := fieldDocMaps(withLessonValues(fields, before, map[string]any{"forecast": 110.0, "unit": "kwh"}))
	if len(got) != 2 || got[0]["value"] != 110.0 || got[0]["reason"] != "model" || got[1]["value"] != "kwh" {
		t.Fatalf("fields %#v", got)
	}
	if fields[0].(map[string]any)["value"] != 100.0 {
		t.Fatal("the model's own reply was changed")
	}
	// Without a lesson the field list keeps the last word, as it does for a proposal.
	same := fieldDocMaps(withLessonValues(fields, map[string]any{"forecast": 90.0}, map[string]any{"forecast": 90.0}))
	if same[0]["value"] != 100.0 {
		t.Fatalf("fields %#v", same)
	}
}
