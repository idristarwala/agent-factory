package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const forecastDesign = `{"id":"weekly-demand","case_definition":"product","skill":"Forecast the next four weeks.","allowed_answers":[],"tools":["forecast_series","delete_everything","forecast_tsfm"],
"agents":[{"id":"forecaster","role":"forecaster","prompt":"Forecast.","tools":["forecast_series","wire_money","forecast_tsfm"]}],"assumptions":[],"questions":[],"change":""}`

// One agent guesses. The team's forecaster calls its tool on every turn that
// still offers one, so it reports only because its last turn is kept for that.
func TestStewardGivesItsAgentsForecastingTools(t *testing.T) {
	var mu sync.Mutex
	var toolResults, offered, offeredAlone []string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		var req struct {
			Tools []struct {
				Function struct{ Name string }
			}
			Messages []struct{ Role, Content string }
		}
		_ = json.Unmarshal(body, &req)
		message := map[string]any{"content": `{"answer":{"answer":10},"answer_kind":"answered","fields":[{"name":"answer","value":10,"reason":"guess","cited_evidence":[]}],"reasons":["guess"],"doubt":0.2,"cited_evidence":[]}`}
		switch {
		case strings.Contains(raw, "You are the steward."):
			message = map[string]any{"content": forecastDesign}
		case strings.Contains(raw, "You form the team"), strings.Contains(raw, "The team has reported."):
			message = map[string]any{"content": `{"specialists":[]}`}
		case strings.Contains(raw, "Synthesize the specialist outputs") && strings.Contains(raw, "TOTAL 400"):
			message = map[string]any{"content": `{"answer":{"answer":400},"answer_kind":"answered","fields":[{"name":"answer","value":400,"reason":"tool","cited_evidence":[]}],"reasons":["tool"],"doubt":0.1,"cited_evidence":[]}`}
		case strings.Contains(raw, "You are one member of a team"):
			mu.Lock()
			for _, tool := range req.Tools {
				offered = append(offered, tool.Function.Name)
			}
			for _, item := range req.Messages {
				if item.Role == "tool" {
					toolResults = append(toolResults, item.Content)
				}
			}
			mu.Unlock()
			message = map[string]any{"content": `{"finding":"TOTAL 400","reasons":["tool"]}`}
			if len(req.Tools) > 0 {
				message = map[string]any{"content": "", "tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{
					"name": "forecast_series", "arguments": `{"values_from":"sales","inventory_from":"stock","horizon":4}`}}}}
			}
		}
		if !strings.Contains(raw, "You are one member of a team") {
			mu.Lock()
			for _, tool := range req.Tools {
				offeredAlone = append(offeredAlone, tool.Function.Name)
			}
			mu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": message}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001}})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model")
	f, err := engine.Open(t.TempDir()+"/tools.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	var rows []map[string]any
	for i := 0; i < 12; i++ {
		rows = append(rows, map[string]any{"sales": "100, 100, 100, 100, 100, 100, 100, 100, 100, 0", "stock": "9, 9, 9, 9, 9, 9, 9, 9, 9, 0", "sku": fmt.Sprintf("p-%d", i), "answer": 390.0 + float64(i)})
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Forecast demand", Cases: cases, MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !build.TeamKept || build.Team.Rate() < 0.9 || build.Single.Rate() > 0.1 || build.Single.Errors > 0 {
		t.Fatalf("kept %v: %s: %+v", build.TeamKept, build.Reason, build.Single)
	}
	if got := build.Agents[0].Tools; len(got) != 1 || got[0] != "forecast_series" {
		t.Fatalf("the steward granted %v", got)
	}
	for _, name := range offered {
		if name != "forecast_series" {
			t.Fatalf("an agent was offered %s", name)
		}
	}
	if !slices.Contains(offeredAlone, "forecast_series") {
		t.Fatal("the single agent it is compared with had no tools")
	}
	for _, name := range offeredAlone {
		if name != "forecast_series" && slices.Contains(forecast.ToolNames(), name) {
			t.Fatalf("the single agent was offered %s, which the steward did not grant", name)
		}
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.PatternVocab.Tools; len(got) != 1 || got[0] != "forecast_series" {
		t.Fatalf("the built domain allows %v", got)
	}
	if len(toolResults) == 0 || !strings.Contains(toolResults[0], `"imputed_stockouts"`) || !strings.Contains(toolResults[0], `"point":[100,100,100,100]`) {
		t.Fatalf("tool results %v", toolResults)
	}
}
