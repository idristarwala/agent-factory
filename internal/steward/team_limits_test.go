package steward

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func draftWithAgent(t *testing.T, fields map[string]any) (Draft, error) {
	t.Helper()
	agent := map[string]any{"id": "scout", "role": "scout", "prompt": "Look.", "tools": []any{"query_sql"}}
	for key, value := range fields {
		agent[key] = value
	}
	return parseStewardDraft(map[string]any{"skill": "Investigate.", "tools": []any{"query_sql"}, "agents": []any{agent}}, 3, []string{"query_sql"})
}

func TestADraftKeepsWhatItDeclaresForAnAgent(t *testing.T) {
	draft, err := draftWithAgent(t, map[string]any{
		"model_tier": "Steward", "permissions": []any{"read"},
		"limits": map[string]any{"max_turns": 8.0, "max_tokens": 50000.0, "max_cost_usd": 0.5, "max_wall_time_seconds": 90.0},
	})
	if err == nil {
		err = TeamLimits{}.holdAgents(&draft)
	}
	if err != nil {
		t.Fatal(err)
	}
	agent, want := draft.Agents[0], model.SpecialistLimits{MaxTurns: 8, MaxTokens: 50000, MaxCostUSD: 0.5, MaxWallTimeSeconds: 90}
	if agent.ModelTier != "steward" || !slices.Equal(agent.Permissions, []string{"read"}) || agent.Limits == nil || *agent.Limits != want || len(draft.Assumptions) != 0 {
		t.Fatalf("agent %+v limits %+v assumptions %v", agent, agent.Limits, draft.Assumptions)
	}
	// The next round shows the steward its own design, and it must read back the same.
	again, err := parseStewardDraft(asMap(canonicalReport(draftDoc(draft))), 3, []string{"query_sql"})
	if err != nil || !reflect.DeepEqual(again.Agents[0], agent) {
		t.Fatalf("read back %+v, %v", again.Agents, err)
	}
}

func TestADraftIsRefusedWhatPolicyForbids(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"model tier": {"model_tier": "gpt-9"},
		"permission": {"permissions": []any{"act"}},
		"needs the":  {"permissions": []any{"web"}},
		"limits":     {"limits": map[string]any{"max_turns": -1.0}},
	} {
		if _, err := draftWithAgent(t, fields); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%v: %v", fields, err)
		}
	}
	for tier, allowed := range map[string][]string{"judge": nil, "steward": {"worker"}} {
		draft, err := draftWithAgent(t, map[string]any{"model_tier": tier})
		if err != nil {
			t.Fatal(err)
		}
		if err := (TeamLimits{ModelTiers: allowed}).holdAgents(&draft); err == nil || !strings.Contains(err.Error(), `agent scout: model tier "`+tier+`" is not allowed`) {
			t.Errorf("tier %s with %v allowed: %v", tier, allowed, err)
		}
	}
}

func TestAnAgentsLimitsStayWithinTheTeams(t *testing.T) {
	draft, err := draftWithAgent(t, map[string]any{"limits": map[string]any{"max_turns": 40.0, "max_tokens": 1e18, "max_cost_usd": 9.0, "max_wall_time_seconds": 60.0}})
	if err == nil {
		err = TeamLimits{Turns: 10, Tokens: 90000}.holdAgents(&draft)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, want := *draft.Agents[0].Limits, (model.SpecialistLimits{MaxTurns: 10, MaxTokens: 90000, MaxCostUSD: 2, MaxWallTimeSeconds: 60}); got != want {
		t.Fatalf("limits %+v", got)
	}
	if len(draft.Assumptions) != 1 || !strings.Contains(draft.Assumptions[0], "10 turns, 90000 tokens, $2.00") {
		t.Fatalf("the draft does not say what was lowered: %v", draft.Assumptions)
	}
}

func TestTeamLimitsAreReadAndChecked(t *testing.T) {
	got, err := ParseTeamLimits(" designs=5, agents=6,rounds=3,replies=4,turns=10,tokens=300000,cost_usd=1.5,seconds=600,model_tiers=Worker|steward")
	want := TeamLimits{Designs: 5, Agents: 6, Rounds: 3, Replies: 4, Turns: 10, Tokens: 300000, CostUSD: 1.5, Seconds: 600, ModelTiers: []string{"worker", "steward"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range []string{"agents", "agents=many", "agents=-1", "agents=1000", "cost_usd=NaN", "speed=3", "model_tiers=gpt-9"} {
		if _, err := ParseTeamLimits(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestABuildsTeamLimitsComeBeforeTheFactorys(t *testing.T) {
	in, err := buildDefaults(BuildSwarmInput{Goal: "Sort"})
	if err != nil || in.MaxRounds != defaultBuildRounds || in.MaxAgents != defaultBuildAgents || !reflect.DeepEqual(in.Team, TeamLimits{}) {
		t.Fatalf("defaults %+v, %v", in, err)
	}
	t.Setenv(TeamLimitsEnv, "designs=5,agents=6,turns=10,model_tiers=worker")
	in, err = buildDefaults(BuildSwarmInput{Goal: "Sort", MaxAgents: 2, Team: TeamLimits{Turns: 7}})
	if err != nil || in.MaxRounds != 5 || in.MaxAgents != 2 || in.Team.Turns != 7 || !slices.Equal(in.Team.ModelTiers, []string{"worker"}) {
		t.Fatalf("with a factory setting %+v, %v", in, err)
	}
	if _, err := buildDefaults(BuildSwarmInput{Goal: "Sort", Team: TeamLimits{Agents: 99}}); err == nil {
		t.Fatal("99 agents were accepted")
	}
	t.Setenv(TeamLimitsEnv, "turns=lots")
	if _, err := buildDefaults(BuildSwarmInput{Goal: "Sort"}); err == nil || !strings.Contains(err.Error(), TeamLimitsEnv) {
		t.Fatalf("a broken setting: %v", err)
	}
}

func TestAnInvestigationsAgentsGetTheOwnersLimits(t *testing.T) {
	agents := []model.SpecialistTemplate{{ID: "a"}, {ID: "b", Limits: &model.SpecialistLimits{MaxTurns: 2, MaxTokens: 5}}}
	got := TeamLimits{Turns: 5, Seconds: 60}.ForInvestigation(agents)
	if *got[0].Limits != (model.SpecialistLimits{MaxTurns: 5, MaxWallTimeSeconds: 60}) || *got[1].Limits != (model.SpecialistLimits{MaxTurns: 2, MaxTokens: 5, MaxWallTimeSeconds: 60}) || agents[0].Limits != nil {
		t.Fatalf("%+v %+v", got[0].Limits, got[1].Limits)
	}
}

func TestATeamGetsRoomForItsAgentsUpToTheOwnersLimit(t *testing.T) {
	agents := []model.SpecialistTemplate{
		{ID: "a", Limits: &model.SpecialistLimits{MaxTokens: 90000, MaxWallTimeSeconds: 200, MaxCostUSD: 2}},
		{ID: "b", Limits: &model.SpecialistLimits{MaxTokens: 60000, MaxWallTimeSeconds: 300, MaxCostUSD: 2}},
	}
	policy := TeamLimits{}.StartingPolicy(4)
	TeamLimits{}.Fit(&policy, agents)
	if policy.MaxTotalTokens != 150000 || policy.MaxWallTimeSeconds != 300 || policy.MaxCostUSD != 2 || policy.MaxRounds != 2 {
		t.Fatalf("policy %+v", policy)
	}
	agents[1].After = []string{"a"}
	TeamLimits{}.Fit(&policy, agents)
	if policy.MaxWallTimeSeconds != 500 {
		t.Fatalf("agents that wait for each other got %v seconds", policy.MaxWallTimeSeconds)
	}
	own := TeamLimits{Tokens: 70000, Seconds: 100, CostUSD: 1, Rounds: 4}
	policy = own.StartingPolicy(4)
	own.Fit(&policy, agents)
	if policy.MaxTotalTokens != 70000 || policy.MaxWallTimeSeconds != 100 || policy.MaxCostUSD != 1 || policy.MaxRounds != 4 {
		t.Fatalf("the owner's limits gave way: %+v", policy)
	}
}
