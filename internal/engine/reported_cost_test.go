package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestSpendingUsesTheCostTheProviderReports(t *testing.T) {
	for _, tc := range []struct {
		name  string
		team  bool
		costs map[string]float64
		mute  int // the call that comes back without a charge
		want  float64
	}{
		{name: "one agent", want: 0.0002},
		{name: "team", team: true, want: 0.0006},
		{name: "team with one call unpriced", team: true, mute: 2, want: 0.5004},
		{name: "operator price wins", costs: map[string]float64{"token": 0.00001}, want: 0.05},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				usage := map[string]any{"prompt_tokens": 4000, "completion_tokens": 1000, "total_tokens": 5000, "cost": 0.0002}
				if int(calls.Add(1)) == tc.mute {
					delete(usage, "cost")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": `{"answer":"grouped","reasons":["same"],"doubt":0.1,"cited_evidence":[]}`}}},
					"usage":   usage,
				})
			}))
			t.Cleanup(llm.Close)
			t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
			t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
			t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
			t.Setenv("OPENAI_COMPATIBLE_MODEL", "maker/not-in-the-price-list")
			f, err := engine.Open(t.TempDir()+"/cost.db", providers.SelectFromEnv(), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			off, mode := false, model.TeamSingle
			if tc.team {
				mode = model.TeamSpecialists
			}
			d, _, err := f.Define(engine.DefineInput{
				Goal: "Group synthetic listings", AllowedAnswers: []string{"grouped", "split"}, CaseDefinition: "listing_set",
				Authorities: map[string][]string{"owner": {"decide", "policy"}}, People: []model.Person{owner()}, UnitCosts: tc.costs,
				Risk: "low", SpendingLimit: 5, HMax: 0.05, ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
				TeamMode: mode, Specialists: []model.SpecialistTemplate{{ID: "width", Role: "width", Prompt: "Compare widths."}},
				SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &off},
			})
			if err != nil {
				t.Fatal(err)
			}
			c, err := f.Admit(d.ID, "set-1", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.ObserveRecords(c.ID, []engine.InlineEvidence{{Name: "listings", Status: "present", Value: "two", Source: "test"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Propose(c.ID, ""); err != nil {
				t.Fatal(err)
			}
			budget, err := f.BudgetSnapshot(d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%.6f", budget["committed"]); got != fmt.Sprintf("%.6f", tc.want) {
				t.Fatalf("spending %v, want %v", budget, tc.want)
			}
			if !tc.team {
				return
			}
			traces, err := f.ListSpecialistTraces(c.ID, d.ID)
			if err != nil || len(traces) != 1 || traces[0].TotalTokens != 15000 {
				t.Fatalf("the trace leaves out a call: %+v %v", traces, err)
			}
		})
	}
}
