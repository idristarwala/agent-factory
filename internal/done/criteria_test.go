package done

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func ptr(v float64) *float64 { return &v }

func TestValidateRejectsUnknownEmptyAndMalformed(t *testing.T) {
	if err := Validate(nil); err == nil {
		t.Fatal("expected nil contract error")
	}
	if err := Validate(&model.DoneCriteria{}); err == nil {
		t.Fatal("expected empty contract error")
	}
	if err := Validate(&model.DoneCriteria{Checks: []model.DoneCheck{{ID: "a", Kind: "nope"}}}); err == nil {
		t.Fatal("expected unknown kind")
	}
	if err := Validate(&model.DoneCriteria{Checks: []model.DoneCheck{{ID: "a", Kind: model.DoneCheckMetric, Metric: "acc", Operator: ">= "}}}); err == nil {
		t.Fatal("expected missing value")
	}
	if err := Validate(&model.DoneCriteria{Checks: []model.DoneCheck{{Kind: model.DoneCheckArtifact, Path: "out.json"}}}); err == nil {
		t.Fatal("expected missing id")
	}
}

func TestMetricBoundaryAndMissing(t *testing.T) {
	criteria := model.DoneCriteria{Checks: []model.DoneCheck{{
		ID: "acc", Kind: model.DoneCheckMetric, Metric: "holdout_accuracy", Operator: ">=", Value: ptr(0.90),
	}}}
	pass := Evaluate(criteria, Context{Metrics: map[string]float64{"holdout_accuracy": 0.90}, Now: "t"})
	if !AllPassed(pass) {
		t.Fatalf("boundary should pass: %#v", pass)
	}
	fail := Evaluate(criteria, Context{Metrics: map[string]float64{"holdout_accuracy": 0.89}, Now: "t"})
	if AllPassed(fail) || fail[0].Observed != "0.89" {
		t.Fatalf("below threshold should fail: %#v", fail)
	}
	missing := Evaluate(criteria, Context{Now: "t"})
	if AllPassed(missing) || missing[0].Observed != "missing" {
		t.Fatalf("missing metric should fail: %#v", missing)
	}
}

func TestPassingTestAndArtifact(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("---\ntitle: ok\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	criteria := model.DoneCriteria{Checks: []model.DoneCheck{
		{ID: "t", Kind: model.DoneCheckTest, Test: "always_pass"},
		{ID: "a", Kind: model.DoneCheckArtifact, Path: "report.json", Schema: "json"},
		{ID: "m", Kind: model.DoneCheckArtifact, Path: "notes.md", Schema: "markdown_front_matter"},
	}}
	got := Evaluate(criteria, Context{ArtifactRoot: dir, Now: "t"})
	if !AllPassed(got) {
		t.Fatalf("expected pass: %#v", got)
	}
	fail := Evaluate(model.DoneCriteria{Checks: []model.DoneCheck{
		{ID: "t", Kind: model.DoneCheckTest, Test: "always_fail"},
		{ID: "missing", Kind: model.DoneCheckArtifact, Path: "nope.json"},
		{ID: "bad", Kind: model.DoneCheckArtifact, Path: "bad.json", Schema: "json"},
	}}, Context{ArtifactRoot: dir, Now: "t"})
	if AllPassed(fail) {
		t.Fatal("expected failures")
	}
}

func TestHashIsStableAcrossPathSeparators(t *testing.T) {
	a := model.DoneCriteria{Checks: []model.DoneCheck{{ID: "art", Kind: model.DoneCheckArtifact, Path: "out/report.json", Schema: "json"}}}
	b := model.DoneCriteria{Checks: []model.DoneCheck{{ID: "art", Kind: model.DoneCheckArtifact, Path: `out\report.json`, Schema: "json"}}}
	ha, err := Hash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := Hash(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb {
		t.Fatalf("hash differed: %s vs %s", ha, hb)
	}
}
