package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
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
