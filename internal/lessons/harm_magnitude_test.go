package lessons

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
)

func TestReplayHarmIsTheScoreDrop(t *testing.T) {
	row := func(base, cand any) map[string]any {
		return map[string]any{"baseline_scores": base, "candidate_scores": cand}
	}
	strict := false
	policy := learning.DefaultHarmPolicy("judgment", "low", 0.05, &strict)
	policy.MaxCaseHarm = 0.25
	for name, c := range map[string]struct {
		row  map[string]any
		want float64
		pass bool
	}{
		"small drop":    {row([]float64{0.9, 0.9}, []float64{0.8, 0.8}), 0.1, true},
		"stored drop":   {row([]any{0.9, 0.9}, []any{0.8, 0.8}), 0.1, true},
		"large drop":    {row([]float64{1, 1}, []float64{0.5, 0.5}), 0.5, false},
		"no scores":     {map[string]any{}, 1, false},
		"half a record": {row([]any{1.0}, []any{"lost"}), 1, false},
		"given harm":    {map[string]any{"harm_magnitude": 0.2, "baseline_scores": []float64{1}, "candidate_scores": []float64{0}}, 0.2, true},
	} {
		cases := harmCasesFromReplay(map[string]any{
			"worse_cases": []string{"c1"}, "replay_cases": map[string]any{"c1": c.row},
		})
		if len(cases) != 1 || cases[0].Magnitude < c.want-1e-9 || cases[0].Magnitude > c.want+1e-9 {
			t.Fatalf("%s: %#v, want %v", name, cases, c.want)
		}
		got := learning.EvaluateHarm(180, 1, 181, learning.BinomialTail(180, 181), 0.001, 0, cases, policy)
		if got.Pass != c.pass {
			t.Fatalf("%s: %#v", name, got)
		}
	}
}
