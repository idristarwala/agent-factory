package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestCapabilityLazyLoadAndWithdrawalInLoop(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		tools, _ := req["tools"].([]any)
		names := toolNamesFromRequest(tools)
		messages, _ := req["messages"].([]any)
		loaded := conversationHas(messages, "loaded")
		withdrew := conversationHas(messages, "withdrawn")
		var message map[string]any
		finish := "stop"
		switch {
		case !containsNameList(names, "rare_lookup") && !loaded:
			if containsNameList(names, "rare_lookup") {
				t.Errorf("deferred tool leaked into turn 1: %v", names)
			}
			message = toolCallMessage("c1", "load_capability", `{"id":"rare"}`)
			finish = "tool_calls"
		case containsNameList(names, "rare_lookup") && !withdrew:
			message = toolCallMessage("c2", "rare_lookup", `{}`)
			finish = "tool_calls"
		case withdrew:
			message = map[string]any{"role": "assistant", "content": "rare lookup complete"}
		default:
			message = toolCallMessage("c3", "unload_capability", `{"id":"rare"}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 6, "completion_tokens": 2, "total_tokens": 8},
		})
	}))
	defer llm.Close()
	f := openLiveFactory(t, llm.URL)
	dir := t.TempDir()
	body := `id: capability-loop
goal: Load a deferred capability
case_definition: item
allowed_answers: [done, cannot_answer]
allowed_actions: [mark]
authorities:
  owner: [decide, act, policy]
spending_limit: 50
h_max: 0.1
expert_time_limit: 10
capabilities:
  - id: rare
    defer_loading: true
    instructions: Use rare_lookup after loading.
    withdraw_after_tools: [rare_lookup]
    inline_tools:
      - name: rare_lookup
        description: rare lookup
        read_only: true
        result: {sku: Z9}
    compaction_survival:
      keep_latest_by: active_plan
      keys: [active_plan, case_constraints]
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Caps\nLoad deferred tools.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, _, err := f.LoadDomain(dir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Find the rare sku")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "" {
		t.Fatalf("empty reply: %#v", got)
	}
	names := []string{}
	for _, call := range got.ToolCalls {
		names = append(names, call.ToolName)
	}
	if !containsAll(names, "load_capability", "rare_lookup") {
		t.Fatalf("calls=%v reply=%s", names, got.Reply)
	}
}

func toolCallMessage(id, name, args string) map[string]any {
	return map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
		"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args},
	}}}
}

func toolNamesFromRequest(tools []any) []string {
	var names []string
	for _, item := range tools {
		m, _ := item.(map[string]any)
		fn, _ := m["function"].(map[string]any)
		names = append(names, fmt.Sprint(fn["name"]))
	}
	return names
}

func conversationHas(messages []any, needle string) bool {
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		if strings.Contains(fmt.Sprint(msg["content"]), needle) {
			return true
		}
	}
	return false
}

func containsNameList(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
