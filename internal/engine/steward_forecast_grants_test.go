package engine

import (
	"context"
	"slices"
	"testing"

	"github.com/idristarwala/agent-factory/internal/forecast"
)

func TestStewardCanGrantEveryForecastTool(t *testing.T) {
	f := openWave1(t)
	draft := stewardDraftDomain{ID: "demand", Skill: "Forecast.", Answers: []string{"yes", "no"}, Tools: append(forecast.ToolNames(), "wire_money")}
	granted := func() []string {
		t.Helper()
		def, _, err := f.stewardDomain(context.Background(), BuildSwarmInput{MaxAgents: 1}, draft, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return def.PatternVocab.Tools
	}
	t.Setenv("AGENT_FACTORY_TSFM_HTTP_URL", "")
	if got := granted(); len(got) != 11 || slices.Contains(got, forecast.ToolForecastTSFM) {
		t.Fatalf("without a foundation model address: %v", got)
	}
	t.Setenv("AGENT_FACTORY_TSFM_HTTP_URL", "http://127.0.0.1:9")
	if got := granted(); !slices.Equal(got, forecast.ToolNames()) {
		t.Fatalf("granted %v, want all of %v", got, forecast.ToolNames())
	}
	if offered := stewardTools(f.grantsFor(BuildSwarmInput{})); len(offered) < len(forecast.ToolNames()) {
		t.Fatalf("the steward is offered %v", offered)
	}
	for _, tool := range f.forecastBuiltinTools() {
		if !slices.Contains(forecast.ToolNames(), tool.Name) {
			t.Fatalf("%s is not a forecast tool", tool.Name)
		}
	}
}
