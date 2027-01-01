package engine_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const investigationDesign = `{"id":"open-scan","case_definition":"dataset","skill":"Investigate the tables.","allowed_answers":[],"tools":["query_sql","run_script","compare_records","score_anomalies","detect_changepoints","discover_causal_graph","localize_multidim_rca"],
"agents":[{"id":"scout","role":"scout","prompt":"Investigate.","tools":["query_sql","run_script","score_anomalies"]}],"assumptions":[],"questions":[],"change":""}`

func investigationTables() map[string][]map[string]any {
	return map[string][]map[string]any{
		"sales": {
			{"id": "1", "store_id": "S1", "qty": 4.0, "period": "baseline"},
			{"id": "2", "store_id": "S2", "qty": 9.0, "period": "actual"},
		},
		"stores": {
			{"store_id": "S1", "region": "north"},
			{"store_id": "S2", "region": "south"},
		},
	}
}

func TestBuildSwarmInvestigationNeedsNoLabeledCases(t *testing.T) {
	var sawSQL, sawScript, sawPattern bool
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		message := map[string]any{"content": `{"findings":[{"statement":"joined sales to stores"}]}`}
		switch {
		case strings.Contains(raw, "You are the steward."):
			message = map[string]any{"content": investigationDesign}
		case strings.Contains(raw, "You investigate a dataset"):
			if strings.Contains(raw, `"tool_call_id"`) || strings.Contains(raw, `"role":"tool"`) {
				message = map[string]any{"content": `{"findings":[{"statement":"joined sales to stores"}]}`}
			} else {
				message = map[string]any{"content": "", "tool_calls": []any{
					map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "query_sql", "arguments": `{"query":"SELECT sales.store_id, stores.region FROM sales JOIN stores ON sales.store_id = stores.store_id"}`}},
					map[string]any{"id": "c2", "type": "function", "function": map[string]any{"name": "run_script", "arguments": `{"script":"result = call('list_tables', {})"}`}},
					map[string]any{"id": "c3", "type": "function", "function": map[string]any{"name": "score_anomalies", "arguments": `{"table":"sales","column":"qty"}`}},
				}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": message}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001}})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "invest-model")
	f, err := engine.Open(t.TempDir()+"/invest.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{
		Goal: "Find unusual store sales", Mode: "investigation", Datasets: investigationTables(), MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || build.DomainID == "" {
		t.Fatalf("build %#v", build)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.AllowedAnswers) != 0 || len(d.AnswerFields) != 0 {
		t.Fatalf("discovery domain still required answers: %#v %#v", d.AllowedAnswers, d.AnswerFields)
	}
	if !containsTask(d.PatternVocab.Tasks, "investigation") {
		t.Fatalf("tasks %v", d.PatternVocab.Tasks)
	}
	for _, name := range []string{"query_sql", "run_script", "score_anomalies"} {
		if !containsName(d.PatternVocab.Tools, name) {
			t.Fatalf("built domain tools %v", d.PatternVocab.Tools)
		}
	}
	runs, err := f.ListInvestigations(build.DomainID)
	if err != nil || len(runs) == 0 {
		t.Fatalf("investigations %v %v", runs, err)
	}
	run := runs[len(runs)-1]
	if len(run.Transcript) < 3 {
		t.Fatalf("transcript %#v", run.Transcript)
	}
	for _, call := range run.Transcript {
		switch call["tool"] {
		case "query_sql":
			sawSQL = true
		case "run_script":
			sawScript = true
		case "score_anomalies":
			sawPattern = true
		}
		if errText, _ := call["error"].(string); errText != "" {
			t.Fatalf("tool %v failed: %s", call["tool"], errText)
		}
	}
	if !sawSQL || !sawScript || !sawPattern {
		t.Fatalf("transcript missed a required tool: %#v", run.Transcript)
	}
}

func TestStewardRejectsAToolItMayNotGrant(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{
			"content": `{"id":"bad","case_definition":"dataset","skill":"Investigate.","allowed_answers":[],"tools":["delete_everything"],"agents":[],"assumptions":[],"questions":[],"change":""}`,
		}}}, "usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001}})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "reject-model")
	f, err := engine.Open(t.TempDir()+"/reject.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{
		Goal: "Find unusual store sales", Mode: "investigation", Datasets: investigationTables(), MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildFailed || !strings.Contains(build.Reason, "delete_everything") {
		t.Fatalf("expected an explicit refusal, got %#v", build)
	}
}

func TestRuntimeStartsAnOpenInvestigation(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		message := map[string]any{"content": `{"findings":[{"statement":"ok"}]}`}
		if strings.Contains(raw, "You investigate a dataset") && !strings.Contains(raw, `"role":"tool"`) {
			message = map[string]any{"content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "query_sql", "arguments": `{"query":"SELECT sales.store_id, stores.region FROM sales JOIN stores ON sales.store_id = stores.store_id"}`}},
				map[string]any{"id": "c2", "type": "function", "function": map[string]any{"name": "run_script", "arguments": `{"script":"result = 1"}`}},
				map[string]any{"id": "c3", "type": "function", "function": map[string]any{"name": "detect_changepoints", "arguments": `{"values":[1,1,1,1,8,8,8,8]}`}},
			}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": message}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10, "cost": 0.000001}})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "runtime-invest")
	f, err := engine.Open(t.TempDir()+"/runtime-invest.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.LoadDomainDefinitionFromAPI("", investigationDomainDef(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.StartDatasetInvestigation(context.Background(), d.ID, "what stands out?", investigationTables()); err != nil {
		t.Fatal(err)
	}
	run, err := f.StartRuntimeInvestigation(d.ID, "what stands out?")
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Transcript) < 3 {
		t.Fatalf("runtime transcript %#v", run.Transcript)
	}
}

func investigationDomainDef() *domains.Domain {
	return &domains.Domain{
		ID: "runtime-scan", Version: "0.1.0", Goal: "Find unusual store sales", CaseDefinition: "dataset",
		Skill: "Investigate the tables.", Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Risk: "low", HMax: 0.05, SpendingLimit: 10, ExpertTimeLimit: 40,
		PatternVocab: model.PatternVocab{Tasks: []string{"investigation"}, Tools: []string{"query_sql", "run_script", "detect_changepoints"}},
	}
}

func containsTask(tasks []string, want string) bool {
	for _, task := range tasks {
		if task == want {
			return true
		}
	}
	return false
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}
