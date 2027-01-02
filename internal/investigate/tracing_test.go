package investigate

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestEachTurnAndToolOfAnInvestigationHasASpan(t *testing.T) {
	recorder := obstest.Record(t)
	session := &Session{Data: sampleDataset(t), Budget: &Budget{MaxCalls: 8}}
	provider := &scriptedProvider{turns: []providers.Response{
		{ToolCalls: []providers.ToolCall{{ID: "c1", Function: providers.ToolCallFunction{Name: ToolListTables, Arguments: `{}`}}}},
		{ToolCalls: []providers.ToolCall{{ID: "c2", Function: providers.ToolCallFunction{Name: "no_such_tool", Arguments: `{}`}}}},
	}}
	ctx, span := obs.Start(context.Background(), "investigation.run")
	if _, err := session.Run(ctx, provider, "what stands out?", ToolNames()); err != nil {
		t.Fatal(err)
	}
	span.End()

	root := recorder.Named("investigation.run")[0]
	turns := recorder.Named("investigation.turn")
	if len(turns) != 3 {
		t.Fatalf("%d turn spans", len(turns))
	}
	for _, turn := range turns {
		if turn.Parent.SpanID() != root.SpanContext.SpanID() {
			t.Error("a turn is not under the investigation")
		}
	}
	listed := recorder.Named("execute_tool " + ToolListTables)
	if len(listed) != 1 || listed[0].Parent.SpanID() != turns[0].SpanContext.SpanID() {
		t.Errorf("tool spans %v", listed)
	}
	if failed := recorder.Named("execute_tool no_such_tool"); len(failed) != 1 || obstest.Attr(failed[0], "error.type") == nil {
		t.Errorf("a refused tool must show its error: %v", failed)
	}
}
