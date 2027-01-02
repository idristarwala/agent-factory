package scorecard

import (
	"maps"
	"strings"
	"testing"
)

func sealedAudit(changes map[string]any) map[string]any {
	audit := map[string]any{"isolated": true, "passed": true, "runs": 3.0, "findings": []any{}}
	maps.Copy(audit, changes)
	return audit
}

func sealedRecord() map[string]any {
	return map[string]any{
		"integrity":       map[string]any{"false_discoveries": sealedAudit(nil), "forecast": sealedAudit(nil), "generality": sealedAudit(nil)},
		"learning_curves": []any{map[string]any{"dataset": "a", "scenario": "b", "future_mutation_ok": true}},
	}
}

func TestOnlySealedAndAuditedRunsArePublished(t *testing.T) {
	if got := integrityErrors(sealedRecord(), "2.0.0"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := integrityErrors(map[string]any{}, "2.0.0"); len(got) != 3 {
		t.Fatalf("a new scorecard without a seal record: %v", got)
	}
	if got := integrityErrors(map[string]any{}, "v1.9.0"); len(got) != 0 {
		t.Fatalf("scorecards from before sealed runs are exempt: %v", got)
	}
	for _, change := range []map[string]any{{"isolated": false}, {"passed": false}, {"runs": 0.0}, {"findings": []any{"x"}}} {
		rec := sealedRecord()
		rec["integrity"].(map[string]any)["forecast"] = sealedAudit(change)
		if got := integrityErrors(rec, "2.0.0"); len(got) != 1 || !strings.Contains(got[0], "forecast") {
			t.Fatalf("%v: %v", change, got)
		}
		// A record that is present must hold for every version.
		if got := integrityErrors(rec, "1.9.0"); len(got) != 1 {
			t.Fatalf("%v: %v", change, got)
		}
	}
	rec := sealedRecord()
	rec["live"] = map[string]any{"status": "recorded"}
	rec["learning_curves"] = []any{map[string]any{"dataset": "a", "scenario": "b"}}
	if got := integrityErrors(rec, "2.0.0"); len(got) != 2 {
		t.Fatalf("live results without an audit and a curve without a future check: %v", got)
	}
}

func TestSealedRunsAreShownAndOldResultsMarked(t *testing.T) {
	card, tables := Build(map[string]any{}, "1.9.0")
	if page := RenderMarkdown(card, tables); !strings.Contains(page, "**Invalid results:**") {
		t.Fatal("the 1.9.0 results are not marked")
	}
	card, tables = Build(sealedRecord(), "1.9.0-corrected")
	page := RenderMarkdown(card, tables)
	if strings.Contains(page, "**Invalid results:**") || !strings.Contains(page, "| forecast | 3 | true | true |") {
		t.Fatal(page)
	}
}
