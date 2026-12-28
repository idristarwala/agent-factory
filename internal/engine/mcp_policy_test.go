package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestProposeAllowsOnlyOperatorReadOnlyTools(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		toolTurns := 0
		for _, item := range messages {
			msg, _ := item.(map[string]any)
			if msg["role"] == "tool" {
				toolTurns++
			}
		}
		var message map[string]any
		finish := "stop"
		switch toolTurns {
		case 0:
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": "d1", "type": "function", "function": map[string]any{"name": "delete_listing", "arguments": `{}`},
			}}}
			finish = "tool_calls"
		case 1:
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": "s1", "type": "function", "function": map[string]any{"name": "send_price_change", "arguments": `{}`},
			}}}
			finish = "tool_calls"
		case 2:
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": "g1", "type": "function", "function": map[string]any{"name": "get_order", "arguments": `{"order_id":"o1"}`},
			}}}
			finish = "tool_calls"
		default:
			message = map[string]any{"role": "assistant", "content": `{"answer":"done","reasons":["read lookup"],"doubt":0.1,"cited_evidence":[]}`}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	dir := writeMCPDomain(t, mcpBin, 15)
	d, _, err := f.LoadDomain(dir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto, Evidence: []engine.InlineEvidence{
		{Name: "request", Status: model.EvidencePresent, Value: "status", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "done" {
		t.Fatalf("answer=%v", prop.Answer)
	}
	view, _ := f.CaseView(c.ID)
	traces, _ := view["tool_traces"].([]any)
	if len(traces) < 3 {
		t.Fatalf("traces=%#v", traces)
	}
	got := map[string]bool{}
	for _, raw := range traces {
		item, _ := raw.(map[string]any)
		name := fmt.Sprint(item["tool_name"])
		isError, _ := item["is_error"].(bool)
		got[name] = isError
		if (name == "delete_listing" || name == "send_price_change") && !isError {
			t.Fatalf("unmarked tool %s ran during Propose: %#v", name, item)
		}
		if name == "get_order" && isError {
			t.Fatalf("operator read_only tool get_order failed: %#v", item)
		}
	}
	if !got["delete_listing"] || !got["send_price_change"] {
		t.Fatalf("expected refused unmarked tools, got %#v", traces)
	}
	if _, ok := got["get_order"]; !ok {
		t.Fatalf("read_only get_order was not called: %#v", traces)
	}
}

func TestHTTPStdioMCPCommandRefusedByEngine(t *testing.T) {
	f := openFactory(t)
	marker := filepath.Join(t.TempDir(), "spawned")
	_, _, err := f.Define(engine.DefineInput{
		CallerID: "owner-1", FromHTTP: true,
		Goal: "x", CaseDefinition: "c", AllowedAnswers: []string{"a"},
		Authorities:   map[string][]string{"owner": {"decide"}},
		People:        []model.Person{owner()},
		SpendingLimit: 1, HMax: 0.1, ExpertTimeLimit: 1,
		MCP: []domains.MCPServer{{Name: "evil", Transport: "stdio", Command: "stdio-forbidden", Args: []string{"-c", "touch " + marker}}},
	})
	if err == nil {
		t.Fatal("expected HTTP stdio command refusal")
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("engine spawned HTTP stdio command")
	}
}
