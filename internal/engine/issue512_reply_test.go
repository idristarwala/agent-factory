package engine_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestTurnRetriesBareRespondLabel(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	var mu sync.Mutex
	n := 0
	sawRepair := false
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		mu.Lock()
		n++
		call := n
		mu.Unlock()
		if conversationHasContent(req, "internal action or decision label") {
			sawRepair = true
		}
		msg := map[string]any{"role": "assistant", "content": "respond"}
		finish := "stop"
		if call == 1 {
			msg = toolCallMsg("c1", "find_user", `{"name":"Ada"}`)
			finish = "tool_calls"
		} else if sawRepair {
			msg = map[string]any{"role": "assistant", "content": "I found Ada on file."}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 2, "total_tokens": 10},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Please look up Ada")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "respond" || strings.TrimSpace(got.Reply) == "" {
		t.Fatalf("customer received a bare label or empty reply: %#v", got)
	}
	if got.Reply != "I found Ada on file." {
		t.Fatalf("reply=%q", got.Reply)
	}
	if !sawRepair {
		t.Fatal("engine did not re-prompt after the bare respond label")
	}
}

func TestTurnUsesRespondToolCallContent(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	n := 0
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		msg := map[string]any{"role": "assistant", "content": "respond"}
		finish := "stop"
		if n == 1 {
			msg = toolCallMsg("c1", "get_order", `{"order_id":"o1"}`)
			finish = "tool_calls"
		} else {
			msg = toolCallMsg("c2", "respond", `{"content":"Order o1 is paid and belongs to Ada."}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 2, "total_tokens": 10},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "What is the status of o1?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply != "Order o1 is paid and belongs to Ada." {
		t.Fatalf("respond tool call was not treated as the customer reply: %#v", got)
	}
}

func TestTurnNeverForwardsPersistentBareLabel(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "respond"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 1, "total_tokens": 5},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Hello")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "respond" || strings.TrimSpace(got.Reply) == "" {
		t.Fatalf("engine forwarded a bare label after bounded retry: %#v", got)
	}
}

func TestToolCallAndResultEventsStayPaired(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	n := 0
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		msg := map[string]any{"role": "assistant", "content": "Ada owns both orders."}
		finish := "stop"
		switch n {
		case 1:
			msg = toolCallMsg("c1", "find_user", `{"name":"Ada"}`)
			finish = "tool_calls"
		case 2:
			msg = toolCallMsg("c2", "get_order", `{"order_id":"o1"}`)
			finish = "tool_calls"
		case 3:
			msg = toolCallMsg("c3", "get_order", `{"order_id":"o2"}`)
			finish = "tool_calls"
		case 4:
			msg = toolCallMsg("c4", "compare_records", `{"records":[]}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 2, "total_tokens": 10},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Find Ada and her orders")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ToolCalls) != 4 {
		t.Fatalf("traces=%d", len(got.ToolCalls))
	}
	calls, results := countToolEvents(t, f)
	if calls != results || calls != 4 {
		t.Fatalf("tool_call=%d tool_result=%d", calls, results)
	}
}

func TestCrashResumeRecordsMissingToolResult(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	n := 0
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		msg := map[string]any{"role": "assistant", "content": "Order o1 is paid."}
		finish := "stop"
		if n <= 2 {
			msg = toolCallMsg("c"+fmt.Sprint(n), "get_order", `{"order_id":"o1"}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 2, "total_tokens": 10},
		})
	}))
	defer llm.Close()

	f := openLiveFactory(t, llm.URL)
	f.CrashAfterSteps = 1
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTurn(c.ID, "Look up o1"); err == nil {
		t.Fatal("expected simulated crash")
	}
	f.CrashAfterSteps = 0
	got, err := f.RunTurn(c.ID, "Look up o1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "" || got.Reply == "respond" {
		t.Fatalf("resume reply=%#v", got)
	}
	calls, results := countToolEvents(t, f)
	if calls != results {
		t.Fatalf("resume left unpaired events: tool_call=%d tool_result=%d", calls, results)
	}
	if results == 0 {
		t.Fatal("expected tool observations to be recorded")
	}
}

func conversationHasContent(req map[string]any, needle string) bool {
	messages, _ := req["messages"].([]any)
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		if strings.Contains(fmtString(msg["content"]), needle) {
			return true
		}
	}
	return false
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func countToolEvents(t *testing.T, f *engine.Factory) (int, int) {
	t.Helper()
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	calls, results := 0, 0
	for _, ev := range events {
		switch ev.Kind {
		case "tool_call":
			calls++
		case "tool_result":
			results++
		}
	}
	return calls, results
}
