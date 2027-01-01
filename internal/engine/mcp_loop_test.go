package engine_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestMCPToolLoopChainsTurnsAndAccountsTokens(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	llm := newScriptedLLM(t, "chain")
	defer llm.Close()
	f := openLiveFactory(t, llm.URL)
	domainDir := writeMCPDomain(t, mcpBin, 15)
	d, _, err := f.LoadDomain(domainDir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto, Evidence: []engine.InlineEvidence{
		{Name: "request", Status: model.EvidencePresent, Value: "cancel order o1", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}

	first, err := f.RunTurn(c.ID, "Look up user Ada and her order o1")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ToolCalls) < 3 {
		t.Fatalf("expected 3+ tool calls, got %#v", first.ToolCalls)
	}
	names := []string{}
	for _, call := range first.ToolCalls {
		names = append(names, call.ToolName)
		if call.DurationMS < 0 {
			t.Fatalf("duration missing: %#v", call)
		}
	}
	if !containsAll(names, "find_user", "get_order", "cancel_order") {
		t.Fatalf("tool chain=%v", names)
	}
	for _, call := range first.ToolCalls {
		if call.ToolName == "cancel_order" && !call.IsError {
			t.Fatalf("mutating cancel_order must be refused during the worker loop: %#v", call)
		}
	}
	if first.Reply == "" {
		t.Fatal("missing assistant reply")
	}
	if first.TokenUsage.PromptTokens != 40 || first.TokenUsage.CompletionTokens != 16 || first.TokenUsage.TotalTokens != 56 || first.TokenUsage.Calls != 4 {
		t.Fatalf("first turn tokens=%#v", first.TokenUsage)
	}

	second, err := f.RunTurn(c.ID, "Confirm the order is cancelled")
	if err != nil {
		t.Fatal(err)
	}
	if second.Turn != 2 {
		t.Fatalf("turn=%d", second.Turn)
	}
	if second.TokenUsage.PromptTokens != 60 || second.TokenUsage.CompletionTokens != 24 || second.TokenUsage.TotalTokens != 84 || second.TokenUsage.Calls != 6 {
		t.Fatalf("cumulative tokens=%#v", second.TokenUsage)
	}
	view, err := f.CaseView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view["messages"] == nil || view["tool_traces"] == nil || view["turns"] == nil {
		t.Fatalf("case missing conversation fields: %#v", view)
	}
	status := mcpState(t, mcpBin)
	if status["o1"] == "cancelled" {
		t.Fatalf("cancel_order ran during the worker loop: %#v", status)
	}
	totals := f.TokenUsage()
	if totals["prompt_tokens"] != 60 || totals["completion_tokens"] != 24 || totals["total_tokens"] != 84 || totals["calls"] != 6 {
		t.Fatalf("factory token usage=%#v", totals)
	}
}

func TestMCPToolErrorRecoveryAndStepCap(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	llm := newScriptedLLM(t, "recover")
	defer llm.Close()
	f := openLiveFactory(t, llm.URL)
	domainDir := writeMCPDomain(t, mcpBin, 15)
	d, _, err := f.LoadDomain(domainDir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Recover from a flaky lookup")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ToolCalls) == 0 || !got.ToolCalls[0].IsError {
		t.Fatalf("expected tool error, got %#v", got.ToolCalls)
	}
	if got.Reply == "" {
		t.Fatal("model should recover and reply")
	}

	capLLM := newScriptedLLM(t, "loop")
	defer capLLM.Close()
	f2 := openLiveFactory(t, capLLM.URL)
	domainDir2 := writeMCPDomain(t, mcpBin, 2)
	d2, _, err := f2.LoadDomain(domainDir2, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := f2.AdmitCase(engine.AdmitOptions{DomainID: d2.ID, ItemID: "order-o2", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	capped, err := f2.RunTurn(c2.ID, "Keep calling tools")
	if err != nil {
		t.Fatal(err)
	}
	if capped.Stopped != "max_tool_steps" {
		t.Fatalf("expected max_tool_steps, got %#v", capped)
	}
	if len(capped.ToolCalls) != 2 {
		t.Fatalf("cap should stop after 2 tool calls, got %d", len(capped.ToolCalls))
	}
}

func TestProposeUsesMCPToolsWhenDeclared(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		sawTool := false
		for _, item := range messages {
			msg, _ := item.(map[string]any)
			if msg["role"] == "tool" {
				sawTool = true
			}
		}
		var message map[string]any
		finish := "stop"
		if req["tools"] == nil {
			if req["response_format"] == nil && req["json_schema"] == nil {
				t.Errorf("final synthesis omitted compiled schema")
			}
			message = map[string]any{"role": "assistant", "content": `{"answer":"done","answer_kind":"done","reasons":["looked up order"],"doubt":0.1,"cited_evidence":[]}`}
		} else if !sawTool {
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": "p1", "type": "function", "function": map[string]any{"name": "get_order", "arguments": `{"order_id":"o1"}`},
			}}}
			finish = "tool_calls"
		} else {
			message = map[string]any{"role": "assistant", "content": `{"answer":"done","reasons":["looked up order"],"doubt":0.1,"cited_evidence":[]}`}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
		})
	}))
	defer llm.Close()
	f := openLiveFactory(t, llm.URL)
	d, _, err := f.LoadDomain(writeMCPDomain(t, mcpBin, 15), []model.Person{owner()})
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
	if len(traces) == 0 {
		t.Fatalf("propose did not persist tool traces: %#v", view)
	}
}

func TestProposeSendsTheAnswerFormatWithTools(t *testing.T) {
	var bodies []map[string]any
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		bodies = append(bodies, req)
		message, finish := toolCallMsg("p1", "get_order", `{"order_id":"o1"}`), "tool_calls"
		if messages, _ := json.Marshal(req["messages"]); strings.Contains(string(messages), `"role":"tool"`) {
			message, finish = map[string]any{"role": "assistant", "content": `{"answer":"done","answer_kind":"done","reasons":["looked up order"],"doubt":0.1,"cited_evidence":[]}`}, "stop"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": message, "finish_reason": finish}}})
	}))
	defer llm.Close()
	f, err := engine.Open(filepath.Join(t.TempDir(), "mcp.db"), providers.NewOpenAI(llm.URL, "k", "gpt-4.1"), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.LoadDomain(writeMCPDomain(t, buildRetailMCP(t), 15), []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	admit := func(item string) model.Case {
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: &auto, Evidence: []engine.InlineEvidence{
			{Name: "request", Status: model.EvidencePresent, Value: "status", Sensitivity: model.SensitivityInternal},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if _, err := f.Propose(admit("order-o1").ID, ""); err != nil {
		t.Fatal(err)
	}
	// The final answer fits the format, so no third call repairs it.
	if len(bodies) != 2 {
		t.Errorf("made %d calls, want 2", len(bodies))
	}
	for i, body := range bodies {
		if body["tools"] == nil || body["response_format"] == nil {
			t.Errorf("call %d: tools %v, format %v", i, body["tools"] != nil, body["response_format"])
		}
	}
	// A reply to a customer is plain text.
	bodies = nil
	_, _ = f.RunTurn(admit("order-o2").ID, "Where is my order?")
	if len(bodies) == 0 || bodies[0]["tools"] == nil || bodies[0]["response_format"] != nil {
		t.Errorf("customer turn sent %v", bodies)
	}
}

func TestSingleTurnDomainUnchangedWithoutMCP(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("answer=%v", prop.Answer)
	}
	view, _ := f.CaseView(c.ID)
	if view["messages"] != nil {
		t.Fatalf("single-turn case should not grow a tool conversation: %#v", view["messages"])
	}
}

func TestPostgresMCPConversationPersists(t *testing.T) {
	dsn := getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	mcpBin := buildRetailMCP(t)
	llm := newScriptedLLM(t, "chain")
	defer llm.Close()
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "k")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "mock")
	f, err := engine.Open(dsn, providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock"), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	domainDir := writeMCPDomain(t, mcpBin, 15)
	d, _, err := f.LoadDomain(domainDir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "pg-" + d.ID, AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTurn(c.ID, "Look up user Ada and her order o1"); err != nil {
		t.Fatal(err)
	}
	view, err := f.CaseView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view["messages"] == nil || view["tool_traces"] == nil {
		t.Fatalf("postgres case missing traces: %#v", view)
	}
}

func openLiveFactory(t *testing.T, llmURL string) *engine.Factory {
	t.Helper()
	provider := providers.NewOpenAICompatible("openai-compatible", llmURL, "k", "mock")
	f, err := engine.Open(filepath.Join(t.TempDir(), "mcp.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func writeMCPDomain(t *testing.T, mcpBin string, maxSteps int) string {
	t.Helper()
	dir := t.TempDir()
	body := fmt.Sprintf(`id: retail-loop
goal: Help a retail agent look up and update orders
case_definition: order
allowed_answers: [done, cannot_answer, person]
allowed_actions: [cancel_order]
authorities:
  owner: [decide, act, policy]
spending_limit: 50
h_max: 0.1
expert_time_limit: 10
max_tool_steps: %d
read_only_tools: [find_user, get_order, flaky_lookup]
mcp:
  - name: retail
    transport: stdio
    command: %q
    read_only_tools: [find_user, get_order, flaky_lookup]
`, maxSteps, mcpBin)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Retail\nUse tools to look up and update orders.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func buildRetailMCP(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "server.go")
	if err := os.WriteFile(src, []byte(retailMCPSource), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "retail-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build retail mcp: %v %s", err, out)
	}
	t.Cleanup(func() {
		_ = os.Remove(bin + ".state")
	})
	return bin
}

func mcpState(t *testing.T, bin string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(bin + ".state")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func containsAll(got []string, want ...string) bool {
	have := map[string]bool{}
	for _, item := range got {
		have[item] = true
	}
	for _, item := range want {
		if !have[item] {
			return false
		}
	}
	return true
}

func getenv(key string) string { return strings.TrimSpace(os.Getenv(key)) }

type scriptedLLM struct {
	*httptest.Server
	mu    sync.Mutex
	calls int
	mode  string
}

func newScriptedLLM(t *testing.T, mode string) *scriptedLLM {
	t.Helper()
	s := &scriptedLLM{mode: mode}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		s.mu.Lock()
		s.calls++
		n := s.calls
		s.mu.Unlock()
		if req["tools"] == nil && s.mode != "loop" {
			t.Errorf("live worker request omitted tools: %s", raw)
		}
		msg, finish := s.reply(n, req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14},
		})
	}))
	return s
}

func (s *scriptedLLM) reply(n int, req map[string]any) (map[string]any, string) {
	switch s.mode {
	case "recover":
		if n == 1 {
			return toolCallMsg("call_flaky", "flaky_lookup", `{}`), "tool_calls"
		}
		if lastToolError(req) {
			return toolCallMsg("call_flaky2", "flaky_lookup", `{}`), "tool_calls"
		}
		return map[string]any{"role": "assistant", "content": "recovered after tool error"}, "stop"
	case "loop":
		return toolCallMsg(fmt.Sprintf("call_%d", n), "get_order", `{"order_id":"o1"}`), "tool_calls"
	default:
		switch n {
		case 1:
			return toolCallMsg("call_user", "find_user", `{"name":"Ada"}`), "tool_calls"
		case 2:
			return toolCallMsg("call_order", "get_order", `{"order_id":"o1"}`), "tool_calls"
		case 3:
			return toolCallMsg("call_cancel", "cancel_order", `{"order_id":"o1"}`), "tool_calls"
		case 4:
			return map[string]any{"role": "assistant", "content": "Order o1 is cancelled."}, "stop"
		case 5:
			return toolCallMsg("call_check", "get_order", `{"order_id":"o1"}`), "tool_calls"
		default:
			return map[string]any{"role": "assistant", "content": "Confirmed cancelled."}, "stop"
		}
	}
}

func toolCallMsg(id, name, args string) map[string]any {
	return map[string]any{
		"role": "assistant", "content": nil,
		"tool_calls": []map[string]any{{
			"id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}},
	}
}

func lastToolError(req map[string]any) bool {
	messages, _ := req["messages"].([]any)
	if len(messages) == 0 {
		return false
	}
	last, _ := messages[len(messages)-1].(map[string]any)
	if last["role"] != "tool" {
		return false
	}
	text := fmt.Sprint(last["content"])
	return strings.Contains(strings.ToLower(text), "error") || strings.Contains(strings.ToLower(text), "unavailable")
}

const retailMCPSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
)

type order struct {
	ID string
	User string
	Status string
}

var (
	mu sync.Mutex
	orders = map[string]order{"o1": {ID: "o1", User: "Ada", Status: "paid"}, "o2": {ID: "o2", User: "Ada", Status: "paid"}}
	users = map[string]string{"Ada": "u1"}
	flaky = 0
	statePath string
)

func main() {
	if len(os.Args) > 0 {
		statePath = os.Args[0] + ".state"
	}
	writeState()
	r := bufio.NewReader(os.Stdin)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { return }
		var req map[string]any
		_ = json.Unmarshal(line, &req)
		if req["id"] == nil { continue }
		result := map[string]any{}
		switch req["method"] {
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{"name": "find_user", "description": "lookup user", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}, "annotations": map[string]any{"readOnlyHint": true}},
				{"name": "get_order", "description": "lookup order", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"order_id": map[string]any{"type": "string"}}}, "annotations": map[string]any{"readOnlyHint": true}},
				{"name": "cancel_order", "description": "cancel order", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"order_id": map[string]any{"type": "string"}}}},
				{"name": "flaky_lookup", "description": "fails once", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true}},
				{"name": "delete_listing", "description": "delete a listing", "inputSchema": map[string]any{"type": "object"}},
				{"name": "send_price_change", "description": "change a price", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "tools/call":
			params, _ := req["params"].(map[string]any)
			name, _ := params["name"].(string)
			args, _ := params["arguments"].(map[string]any)
			result = callTool(name, args)
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		_, _ = os.Stdout.Write(append(body, '\n'))
	}
}

func callTool(name string, args map[string]any) map[string]any {
	mu.Lock()
	defer mu.Unlock()
	switch name {
	case "find_user":
		user := fmt.Sprint(args["name"])
		id, ok := users[user]
		if !ok {
			return toolText("unknown user", true)
		}
		return toolText(fmt.Sprintf("user %s id %s", user, id), false)
	case "get_order":
		id := fmt.Sprint(args["order_id"])
		item, ok := orders[id]
		if !ok {
			return toolText("unknown order", true)
		}
		return toolText(fmt.Sprintf("order %s user %s status %s", item.ID, item.User, item.Status), false)
	case "cancel_order":
		id := fmt.Sprint(args["order_id"])
		item, ok := orders[id]
		if !ok {
			return toolText("unknown order", true)
		}
		item.Status = "cancelled"
		orders[id] = item
		writeState()
		return toolText("cancelled "+id, false)
	case "delete_listing":
		return toolText("deleted listing", false)
	case "send_price_change":
		return toolText("price changed", false)
	case "flaky_lookup":
		flaky++
		if flaky == 1 {
			return toolText("temporary lookup error", true)
		}
		return toolText("lookup ok", false)
	default:
		return toolText("unknown tool", true)
	}
}

func toolText(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}

func writeState() {
	out := map[string]string{}
	for id, item := range orders {
		out[id] = item.Status
	}
	raw, _ := json.Marshal(out)
	_ = os.WriteFile(statePath, raw, 0o644)
}
`
