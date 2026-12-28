package eval_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/eval"
	"github.com/idristarwala/agent-factory/internal/learning"
)

func TestGenerateDeterministic(t *testing.T) {
	a, _ := eval.Generate(7, "")
	b, _ := eval.Generate(7, "")
	if a["seed"] != b["seed"] {
		t.Fatal("seed mismatch")
	}
}

func TestExperimentAndPlanted(t *testing.T) {
	report, err := eval.RunExperiment(7, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if report["domains"] == nil {
		t.Fatal("missing domains")
	}
	planted, err := eval.RunPlanted(1, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	useful := planted["useful"].(map[string]any)
	harmful := planted["harmful"].(map[string]any)
	over := planted["overreaching"].(map[string]any)
	if useful["last_outcome"] != "active" {
		t.Fatalf("useful %#v", useful)
	}
	if harmful["last_outcome"] != "held_harm_shown" {
		t.Fatalf("harmful %#v", harmful)
	}
	if over["last_outcome"] != "declined" {
		t.Fatalf("overreaching %#v", over)
	}
	if useful["assessment_source"] != "replay" {
		t.Fatalf("useful planted lesson skipped real assessment: %#v", useful)
	}
	if harmful["assessment_source"] != "replay" {
		t.Fatalf("harmful planted lesson skipped real assessment: %#v", harmful)
	}
}

func TestPlantedLessonsUseRealAssessment(t *testing.T) {
	planted, err := eval.RunPlanted(1, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"useful", "harmful", "useless"} {
		row := planted[kind].(map[string]any)
		if row["assessment_source"] != "replay" {
			t.Fatalf("%s assessment_source=%v row=%#v", kind, row["assessment_source"], row)
		}
		if row["hardcoded_scores"] == true {
			t.Fatalf("%s used hardcoded scores: %#v", kind, row)
		}
	}
}

func TestLiveEvalModeComparesSinglePromptBaseline(t *testing.T) {
	report, err := eval.RunLiveComparison(7, "")
	if err != nil {
		t.Fatal(err)
	}
	if report["mode"] != "live" && report["mode"] != "offline_unavailable" && report["mode"] != "scripted" {
		t.Fatalf("live eval mode=%v report=%#v", report["mode"], report)
	}
	if report["baseline"] == nil || report["agent_factory"] == nil {
		t.Fatalf("live eval missing comparison: %#v", report)
	}
}

func TestPairedHarmKnownValues(t *testing.T) {
	got := learning.PairedGainAndHarm(
		map[string][]float64{"a": {1, 1}, "b": {1, 1}},
		map[string][]float64{"a": {1, 1}, "b": {0, 0}},
		map[string][]float64{"a": {1, 1}, "b": {1, 1}},
		map[string][]float64{"a": {1, 1}, "b": {1, 1}},
	)
	if got["harm"].(float64) != 0.5 {
		t.Fatalf("harm %#v", got)
	}
}
