package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestForecastToolsRegisterAndStayLabeled(t *testing.T) {
	f := &Factory{}
	tools := f.forecastBuiltinTools()
	if len(tools) != len(forecast.ToolNames()) {
		t.Fatalf("tools=%d names=%d", len(tools), len(forecast.ToolNames()))
	}
	for _, tool := range tools {
		if !tool.ReadOnly {
			t.Fatalf("%s must be read_only", tool.Name)
		}
	}
	d := model.Domain{PatternVocab: model.PatternVocab{Tasks: []string{"forecasting"}}}
	if !forecastToolsEnabled(d) {
		t.Fatal("forecasting task should enable tools")
	}
	numeric := model.Domain{Scoring: &model.ScoringConfig{Mode: "numeric"}}
	if forecastToolsEnabled(numeric) {
		t.Fatal("numeric scoring alone must not add forecasting tools")
	}
	got, handled, err := f.handleForecastTool(forecast.ToolForecastSeries, map[string]any{
		"values":  []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0, 11.0, 12.0, 13.0, 14.0},
		"horizon": 3, "period": 7,
	})
	if err != nil || !handled {
		t.Fatalf("handle: %v handled=%v", err, handled)
	}
	row := got.(map[string]any)
	if row["engine"] != forecast.EngineGoFallback {
		t.Fatalf("engine=%v", row["engine"])
	}
	if _, _, err := f.handleForecastTool(forecast.ToolForecastTSFM, map[string]any{"values": []any{1.0, 2.0, 3.0}, "horizon": 2}); err == nil {
		t.Fatal("tsfm must fail without weights")
	}
}

func TestForecastMCPToolsListed(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range forecastMCPTools() {
		names[tool["name"].(string)] = true
	}
	if !names[forecast.ToolForecastSeries] || !names[forecast.ToolReconcileHierarchy] {
		t.Fatalf("mcp tools=%v", names)
	}
}

// A model can name any tool. Only one that this agent was offered may run.
func TestOnlyOfferedForecastToolsRun(t *testing.T) {
	f := openTrustFactory(t)
	d := model.Domain{ID: "weekly", PatternVocab: model.PatternVocab{Tasks: []string{"forecasting"}, Tools: []string{forecast.ToolForecastSeries}}}
	call := func(tools []registeredTool, name string) model.ToolTrace {
		return f.executeToolCall(liveContext(), model.Case{ID: "c1", DomainID: d.ID}, d, tools, providers.ToolCall{
			ID: "t1", Function: providers.ToolCallFunction{Name: name, Arguments: `{"values":[1,2,3,4,5,6],"horizon":2}`}}, 1, nil, nil)
	}
	offered := f.domainForecastTools(d)
	if len(offered) != 1 {
		t.Fatalf("the domain offers %d tools", len(offered))
	}
	if got := call(offered, forecast.ToolForecastSeries); got.IsError {
		t.Fatalf("the granted tool failed: %v", got.Result)
	}
	for _, name := range []string{forecast.ToolForecastTSFM, forecast.ToolReconcileHierarchy} {
		if got := call(offered, name); !got.IsError || fmt.Sprint(got.Result) != "unknown tool "+name {
			t.Fatalf("%s ran without being offered: %v", name, got.Result)
		}
		if _, err := f.callDiscoveryRegistryTool(d, name, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown discovery tool") {
			t.Fatalf("%s ran in discovery without being offered: %v", name, err)
		}
	}
	if got := call(nil, forecast.ToolForecastSeries); !got.IsError {
		t.Fatal("an agent with no tools ran one")
	}
	draft := parseStewardDraft(map[string]any{"tools": []any{forecast.ToolForecastTSFM}, "agents": []any{
		map[string]any{"id": "a", "role": "a", "prompt": "Forecast.", "tools": []any{forecast.ToolForecastTSFM}}}}, 3, stewardGrants)
	if len(draft.Agents) != 1 || len(draft.Tools) > 0 || len(draft.Agents[0].Tools) > 0 {
		t.Fatalf("the draft was granted %v and %+v", draft.Tools, draft.Agents)
	}
}

func TestSeriesByNameKeepsEvidenceStates(t *testing.T) {
	f := openTrustFactory(t)
	facts := []model.Evidence{
		{ID: "e1", Name: "sales", Status: model.EvidencePresent, Value: "3, 4, 5"},
		{ID: "e2", Name: "stock", Status: model.EvidenceFailed, Value: "1, 2"},
		{ID: "e3", Name: "returns", Status: model.EvidenceUnknown},
		{ID: "e4", Name: "margin", Status: model.EvidencePresent, Value: "hunter2 9", Sensitivity: model.SensitivitySecret},
		{ID: "e5", Name: "old", Status: model.EvidencePresent, Value: "7, 8", Removed: true},
		{ID: "e6", Name: "note", Status: model.EvidencePresent, Value: "1, private words"},
	}
	var ids []string
	for _, fact := range facts {
		ids = append(ids, fact.ID)
		if err := f.Store.Put("evidence", fact.ID, fact); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Store.Put("snapshot", "s1", model.Snapshot{ID: "s1", EvidenceIDs: ids}); err != nil {
		t.Fatal(err)
	}
	c := model.Case{ID: "c1", SnapshotID: "s1", Input: map[string]any{"stock": "9, 9", "margin": "6, 6", "week": "1, 2"}}
	fill := func(name string) (map[string]any, error) {
		return f.fillSeries(liveContext(), c, map[string]any{"values_from": name})
	}
	for _, name := range []string{"sales", "week"} {
		if got, err := fill(name); err != nil || got["values"] == nil {
			t.Fatalf("%s: %v %v", name, got, err)
		}
	}
	for name, want := range map[string]string{"stock": "is failed", "returns": "is unknown", "margin": "no evidence named", "old": "no evidence named", "note": "item 2 is not a number"} {
		_, err := fill(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "private") {
			t.Fatalf("%s repeats what the evidence holds: %v", name, err)
		}
	}
	if _, err := fill("nothing"); err == nil || !strings.HasSuffix(err.Error(), "it has note, returns, sales, stock, week") {
		t.Fatalf("the names on offer: %v", err)
	}
}

func TestAnswersComparedAsTextAndNumbers(t *testing.T) {
	for _, tt := range []struct {
		got, want string
		same      bool
	}{{"a+b;c", "a+b; c", true}, {" red  shoe ", "red shoe", true}, {"1 2", "12", false}, {"a b", "ab", false}} {
		if sameText(tt.got, tt.want) != tt.same {
			t.Errorf("%q and %q: want same %v", tt.got, tt.want, tt.same)
		}
	}
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "units", Type: "number"}}}
	for _, tt := range []struct {
		got, want any
		near      float64
	}{{90.0, 100.0, 0.9}, {"100", 100.0, 1}, {500.0, 100.0, 0}, {0.0, 0.0, 1}, {3.0, 0.0, 0}, {"NaN", 100.0, 0}, {"many", 100.0, 0}, {nil, 100.0, 0}} {
		if near, _ := closeness(d, map[string]any{"units": tt.got}, tt.want); near != tt.near {
			t.Errorf("%v for %v: %v", tt.got, tt.want, near)
		}
	}
}
