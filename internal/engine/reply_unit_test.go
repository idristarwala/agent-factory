package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestBareCustomerLabelAndRespondAction(t *testing.T) {
	if !isBareCustomerLabel("respond") || !isBareCustomerLabel("  ") || !isBareCustomerLabel("cannot_answer") {
		t.Fatal("expected bare labels to be rejected")
	}
	if isBareCustomerLabel("I found Ada on file.") {
		t.Fatal("real reply rejected")
	}
	reply, tools, ready := customerReplyFromModel(providers.Response{
		Text: "respond",
		ToolCalls: []providers.ToolCall{{
			ID: "c1", Function: providers.ToolCallFunction{Name: "respond", Arguments: `{"content":"Hello from the store."}`},
		}},
	})
	if !ready || reply != "Hello from the store." || len(tools) != 0 {
		t.Fatalf("respond tool call reply=%q tools=%d ready=%v", reply, len(tools), ready)
	}
	reply, _, ready = customerReplyFromModel(providers.Response{Text: `{"name":"respond","arguments":{"content":"The order is paid."}}`})
	if !ready || reply != "The order is paid." {
		t.Fatalf("react respond json reply=%q ready=%v", reply, ready)
	}
}
