package engine_test

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// The provider takes the request and never answers. It can still bill it, so the
// domain counts it, and no money stays held.
func TestACallWithoutAnAnswerCountsInTheDomainBudget(t *testing.T) {
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "300ms")
	t.Setenv("AGENT_FACTORY_HTTP_READ_TIMEOUT", "300ms")
	t.Setenv("AGENT_FACTORY_HTTP_RETRIES", "1")
	release := make(chan struct{})
	llm := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(llm.Close)
	t.Cleanup(func() { close(release) })
	f, err := engine.Open(t.TempDir()+"/lost.db", providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "never-answers"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	def := &domains.Domain{
		ID: "lost", Version: "1", Goal: "Sort items", CaseDefinition: "item", AllowedAnswers: []string{"yes", "no"},
		Skill: "Answer yes or no.", Sources: []map[string]any{{"name": "product"}},
		Checks: []map[string]any{{"name": "format"}}, Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Risk: "low", HMax: 0.05, SpendingLimit: 5, ExpertTimeLimit: 40, ExecutionMode: model.ModePractice,
		MaxTokens: 1000, UnitCosts: map[string]float64{"completion_token": 0.001, "prompt_token": 0.00000001},
	}
	d, _, err := f.LoadDomainDefinitionFromAPI("", def, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Propose(newWebCase(t, f, d).ID, "")
	if err == nil {
		t.Fatal("the call should have failed")
	}
	snap, err := f.Store.BudgetSnapshot(d.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if snap["reserved"] != 0 || math.Abs(snap["committed"]-2) > 0.01 {
		t.Fatalf("budget %v, want $2: the call was sent twice and could have used 1000 tokens each time", snap)
	}
}
