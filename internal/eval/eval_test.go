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
