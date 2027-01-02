package domaintest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	if lift := SkillLift(report, disabled); lift != 0 {
		t.Fatalf("the same scripted answer gave a skill lift of %v", lift)
	}
}

type recordingProvider struct {
	scriptedProvider
	seen []string
}

func (r *recordingProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return providers.Response{}, err
	}
	r.seen = append(r.seen, string(raw))
	return r.scriptedProvider.Complete(ctx, req)
}

func TestSkillsDisabledHidesTheSkillFromTheModel(t *testing.T) {
	const marker = "MARKER-ONLY-IN-SKILL"
	domain := t.TempDir()
	if err := os.CopyFS(domain, os.DirFS(filepath.Join("..", "..", "examples", "product-grouping"))); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(domain, "SKILL.md")
	raw, err := os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, append(raw, "\n"+marker+"\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, disabled := range []bool{false, true} {
		provider := &recordingProvider{}
		provider.script = []providers.Response{{
			Text:   `{"answer":"split","reasons":["widths differ"],"doubt":0.1,"cited_evidence":[]}`,
			Parsed: map[string]any{"answer": "split", "reasons": []any{"widths differ"}, "doubt": 0.1, "cited_evidence": []any{}},
		}}
		if _, err := RunTree(t.TempDir(), domain, TreeOptions{SkillsDisabled: disabled, Provider: provider}); err != nil {
			t.Fatal(err)
		}
		if len(provider.seen) == 0 {
			t.Fatal("the model was not called")
		}
		if got := strings.Contains(strings.Join(provider.seen, "\n"), marker); got == disabled {
			t.Fatalf("SkillsDisabled=%v, skill in the request: %v", disabled, got)
		}
	}
}

func TestCallerThresholdsWinOverThePack(t *testing.T) {
	domain := t.TempDir()
	if err := os.CopyFS(domain, os.DirFS(filepath.Join("..", "..", "examples", "product-grouping"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(domain, "test.yaml"), []byte("min_exact_match: 0.1\nmin_check_pass: 0.2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, _ := Run(domain, Options{MinExactMatch: 0.95})
	if report.Thresholds.MinExactMatch != 0.95 || report.Thresholds.MinCheckPass != 0.2 {
		t.Fatalf("thresholds %#v", report.Thresholds)
	}
}
