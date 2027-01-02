package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const demandDesign = `{"id":"daily-demand","case_definition":"product","skill":"Forecast tomorrow's demand.","allowed_answers":[],"tools":[],
"agents":[],"assumptions":[],"questions":[],"change":""}`

var historyJSON = regexp.MustCompile(`\\?"history\\?"\s*:\s*\\?"([^"\\]+)\\?"`)

func demandCases(t *testing.T) []engine.LabeledCase {
	t.Helper()
	var rows []map[string]any
	for i := 0; i < 12; i++ {
		today := 100.0 + float64(i)
		next := today + 4
		rows = append(rows, map[string]any{
			"history": fmt.Sprintf("%.0f, %.0f, %.0f", today-2, today-1, today),
			"sku":     fmt.Sprintf("p-%d", i),
			"answer":  next,
		})
	}
	cases, err := engine.PastCases(rows, "answer")
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func lastSales(raw string) float64 {
	matches := historyJSON.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return 0
	}
	parts := strings.FieldsFunc(matches[len(matches)-1][1], func(r rune) bool { return r == ',' || r == ' ' })
	n, _ := strconv.ParseFloat(parts[len(parts)-1], 64)
	return n
}

func nextDemand(raw string) float64 {
	return lastSales(raw) + 4
}

func demandFactory(t *testing.T, answer func(raw string) float64) *engine.Factory {
	t.Helper()
	return demandFactoryFunc(t, answer)
}

func demandFactoryFunc(t *testing.T, answer func(raw string) float64) *engine.Factory {
	t.Helper()
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		content := fmt.Sprintf(`{"answer":{"answer":%v},"answer_kind":"answered","fields":[{"name":"answer","value":%v,"reason":"n","cited_evidence":[]}],"reasons":["n"],"doubt":0.1,"cited_evidence":[]}`, answer(raw), answer(raw))
		if strings.Contains(raw, "You are the steward.") {
			content = demandDesign
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": content}}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001},
		})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model-demand")
	f, err := engine.Open(t.TempDir()+"/demand.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestRepeatingTodayIsNotGoalMet(t *testing.T) {
	f := demandFactory(t, lastSales)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || build.GoalMet == nil || *build.GoalMet {
		t.Fatalf("repeating today should not meet the goal: %+v", build)
	}
	if build.Baseline == nil || build.Skill == nil || *build.Skill > 0.01 {
		t.Fatalf("baseline %+v skill %v", build.Baseline, build.Skill)
	}
	if build.BaselineRate == nil || *build.BaselineRate < 0.9 {
		t.Fatalf("repeating today should already be close, got %v", build.BaselineRate)
	}
	if !strings.Contains(build.Reason, "repeating today's value") {
		t.Fatalf("reason %s", build.Reason)
	}
}

func TestADesignThatBeatsTodayMeetsTheGoal(t *testing.T) {
	f := demandFactory(t, nextDemand)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || build.GoalMet == nil || !*build.GoalMet {
		t.Fatalf("a design that beats today should meet the goal: %s %+v", build.Reason, build.Single)
	}
	if !strings.Contains(build.Reason, "repeating today's value is ") || !strings.Contains(build.Reason, "close, skill ") {
		t.Fatalf("the summary leaves the baseline out: %s", build.Reason)
	}
	if build.Skill == nil || build.DesignRate == nil || build.BaselineRate == nil || *build.Skill < 0.10 || *build.DesignRate <= *build.BaselineRate {
		t.Fatalf("design %v baseline %v skill %v", build.DesignRate, build.BaselineRate, build.Skill)
	}
}

func TestMinSkillRefusesInvalidValues(t *testing.T) {
	f := demandFactory(t, lastSales)
	for _, skill := range []float64{-0.1, math.NaN(), math.Inf(1)} {
		if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MinSkill: skill}); err == nil {
			t.Fatalf("min skill %v should be refused", skill)
		}
	}
}

func TestCustomMinSkillChangesTheGoalCheck(t *testing.T) {
	slight := func(raw string) float64 { return lastSales(raw) + 0.2 }
	strict := demandFactory(t, slight)
	build, err := strict.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if build.GoalMet == nil || *build.GoalMet || build.Skill == nil || *build.Skill >= 0.10 {
		t.Fatalf("about 5%% skill should miss the default margin: skill %v met %v reason %s", build.Skill, build.GoalMet, build.Reason)
	}
	loose := demandFactory(t, slight)
	passed, err := loose.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", DomainID: "demand-loose", Cases: demandCases(t), MaxRounds: 1, MinSkill: 0.02})
	if err != nil {
		t.Fatal(err)
	}
	if passed.GoalMet == nil || !*passed.GoalMet {
		t.Fatalf("the same design should pass a 2%% margin: skill %v reason %s", passed.Skill, passed.Reason)
	}
}

func TestLowClosenessStillReportsBaseline(t *testing.T) {
	f := demandFactory(t, func(raw string) float64 { return lastSales(raw) - 40 })
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if build.GoalMet == nil || *build.GoalMet {
		t.Fatalf("a poor forecast should miss the goal: %s", build.Reason)
	}
	if build.Baseline == nil || build.Skill == nil || build.DesignRate == nil || build.BaselineRate == nil {
		t.Fatalf("baseline and skill should still be reported: %+v", build)
	}
	if !strings.Contains(build.Reason, "held-back answers") {
		t.Fatalf("the closeness failure should stay first: %s", build.Reason)
	}
}

func TestImproveDefaultsMinSkill(t *testing.T) {
	betterDesign := strings.Replace(demandDesign, "Forecast tomorrow's demand.", "Forecast tomorrow's demand from the recent trend.", 1)
	improving := false
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		answer := lastSales(raw)
		if strings.Contains(raw, "from the recent trend") {
			answer = nextDemand(raw)
		}
		content := fmt.Sprintf(`{"answer":{"answer":%v},"answer_kind":"answered","fields":[{"name":"answer","value":%v,"reason":"n","cited_evidence":[]}],"reasons":["n"],"doubt":0.1,"cited_evidence":[]}`, answer, answer)
		if strings.Contains(raw, "You are the steward.") {
			content = demandDesign
			if improving {
				content = betterDesign
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": content}}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001},
		})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model-demand")
	f, err := engine.Open(t.TempDir()+"/demand.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: demandCases(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	improving = true
	improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(improved.Reason, "unchanged") {
		t.Fatalf("improve should adopt the better design: %s", improved.Reason)
	}
	if improved.Baseline == nil || improved.MinSkill == nil || *improved.MinSkill != 0.10 {
		t.Fatalf("improve should score the baseline and default min skill: baseline %v min skill %v reason %s", improved.Baseline, improved.MinSkill, improved.Reason)
	}
}
