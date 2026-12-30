package domaintest

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestHermeticTreeHarnessRunsOffline(t *testing.T) {
	work := t.TempDir()
	domain := filepath.Join("..", "..", "examples", "product-grouping")
	report, err := RunTree(work, domain, TreeOptions{
		Script: []providers.Response{{
			Text:   `{"answer":"split","reasons":["widths differ"],"doubt":0.1,"cited_evidence":[]}`,
			Parsed: map[string]any{"answer": "split", "reasons": []any{"widths differ"}, "doubt": 0.1, "cited_evidence": []any{}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.CaseID == "" {
		t.Fatal("expected a case id")
	}
	disabled, err := RunTree(t.TempDir(), domain, TreeOptions{SkillsDisabled: true, Script: []providers.Response{{
		Text:   `{"answer":"split","reasons":["widths differ"],"doubt":0.1,"cited_evidence":[]}`,
		Parsed: map[string]any{"answer": "split", "reasons": []any{"widths differ"}, "doubt": 0.1, "cited_evidence": []any{}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = SkillLift(report, disabled)
}
