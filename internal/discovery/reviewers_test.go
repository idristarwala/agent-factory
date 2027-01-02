package discovery

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestReviewersNeedDifferentModels(t *testing.T) {
	named := func(id string) providers.Provider { return &debater{model: id} }
	if _, problem := PickReviewers(named("w"), named("s"), named("j"), named("a")); problem != "" {
		t.Fatal(problem)
	}
	for want, team := range map[string][4]providers.Provider{
		"the arbiter and the judge use the same model":   {named("w"), named("s"), named("j"), named("J")},
		"the arbiter and the steward use the same model": {named("w"), named("x"), named("j"), named("lab/x")},
		"the steward and the worker use the same model":  {named("w"), named("w"), named("j"), named("a")},
		"the judge has no model":                         {named("w"), named("s"), providers.NewOffline(), named("a")},
		"the arbiter has no model":                       {named("w"), named("s"), named("j"), nil},
	} {
		if _, problem := PickReviewers(team[0], team[1], team[2], team[3]); problem != want {
			t.Errorf("got %q, want %q", problem, want)
		}
	}
}

// The documented setup has to be one that a debate can run on.
func TestDocumentedModelsGiveThreeDifferentReviewers(t *testing.T) {
	page, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`(?m)^export (AGENT_FACTORY_(?:PROVIDER|(?:WORKER|STEWARD|JUDGE|ARBITER)_MODEL)|OPENAI_COMPATIBLE_(?:BASE_URL|MODEL))=(\S+)$`).FindAllStringSubmatch(string(page), -1)
	if len(set) < 7 {
		t.Fatalf("the example is gone: %v", set)
	}
	for _, pair := range set {
		t.Setenv(pair[1], pair[2])
	}
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test-key")
	roles := providers.BindRoles(providers.SelectFromEnv())
	team, problem := PickReviewers(roles.For("worker"), roles.For("steward"), roles.For("judge"), roles.For("arbiter"))
	if problem != "" {
		t.Fatal(problem)
	}
	for want, p := range map[string]providers.Provider{"x-ai/grok-4.7": team.Critic, "anthropic/claude-sonnet-5.6": team.Falsifier, "openai/gpt-6.3-astra": team.Arbiter} {
		if got := providers.ModelOf(p); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	// An arbiter without a model of its own is the judge again.
	t.Setenv("AGENT_FACTORY_ARBITER_MODEL", "")
	os.Unsetenv("AGENT_FACTORY_ARBITER_MODEL")
	roles = providers.BindRoles(providers.SelectFromEnv())
	if _, problem := PickReviewers(roles.For("worker"), roles.For("steward"), roles.For("judge"), roles.For("arbiter")); !strings.Contains(problem, "same model") {
		t.Fatalf("problem %q", problem)
	}
}
