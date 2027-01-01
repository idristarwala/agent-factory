package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestBareCustomerLabelAndRespondAction(t *testing.T) {
	if !IsBareCustomerLabel("respond") || !IsBareCustomerLabel("  ") || !IsBareCustomerLabel("cannot_answer") {
		t.Fatal("expected bare labels to be rejected")
	}
	if IsBareCustomerLabel("I found Ada on file.") {
		t.Fatal("real reply rejected")
	}
	reply, tools, ready := CustomerReplyFromModel(providers.Response{
		Text: "respond",
		ToolCalls: []providers.ToolCall{{
			ID: "c1", Function: providers.ToolCallFunction{Name: "respond", Arguments: `{"content":"Hello from the store."}`},
		}},
	})
	if !ready || reply != "Hello from the store." || len(tools) != 0 {
		t.Fatalf("respond tool call reply=%q tools=%d ready=%v", reply, len(tools), ready)
	}
	reply, _, ready = CustomerReplyFromModel(providers.Response{Text: `{"name":"respond","arguments":{"content":"The order is paid."}}`})
	if !ready || reply != "The order is paid." {
		t.Fatalf("react respond json reply=%q ready=%v", reply, ready)
	}
}
