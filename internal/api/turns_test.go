package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestCaseTurnsAPIAndTrace(t *testing.T) {
	mcpBin := buildAPIRetailMCP(t)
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
				"id": "c1", "type": "function", "function": map[string]any{"name": "find_user", "arguments": `{"name":"Ada"}`},
			}}}
			finish = "tool_calls"
		case 1:
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": "c2", "type": "function", "function": map[string]any{"name": "get_order", "arguments": `{"order_id":"o1"}`},
			}}}
			finish = "tool_calls"
		default:
			message = map[string]any{"role": "assistant", "content": "Ada owns order o1."}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 3, "total_tokens": 11},
		})
	}))
	defer llm.Close()

	provider := providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock")
	f, err := engine.Open(filepath.Join(t.TempDir(), "turns.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	manifest := fmt.Sprintf(`id: retail-api
goal: Look up retail orders
case_definition: order
allowed_answers: [done, cannot_answer]
authorities:
  owner: [decide]
spending_limit: 20
h_max: 0.1
expert_time_limit: 5
read_only_tools: [find_user, get_order]
mcp:
  - name: retail
    transport: stdio
    command: %s
    read_only_tools: [find_user, get_order]
`, mcpBin)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\nUse tools.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := f.LoadDomain(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	domainID := loaded.ID
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{"domain_id": domainID, "item_id": "o1", "auto_advance": false})
	caseID := admitted["id"].(string)

	turn := post(t, token, srv.URL+"/api/cases/"+caseID+"/turns", map[string]any{"content": "Who owns order o1?"})
	if turn["reply"] != "Ada owns order o1." {
		t.Fatalf("turn=%#v", turn)
	}
	calls, _ := turn["tool_calls"].([]any)
	if len(calls) != 2 {
		t.Fatalf("tool_calls=%#v", turn["tool_calls"])
	}
	usage, _ := turn["token_usage"].(map[string]any)
	if usage["total_tokens"] != float64(33) || usage["calls"] != float64(3) {
		t.Fatalf("usage=%#v", usage)
	}

	got := getMap(t, token, srv.URL+"/api/cases/"+caseID)
	if got["id"] != caseID || got["messages"] == nil || got["tool_traces"] == nil {
		t.Fatalf("case view=%#v", got)
	}
}

func getMap(t *testing.T, token, url string) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %s %s", url, resp.Status, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func buildAPIRetailMCP(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "server.go")
	body := `package main
import ("bufio"; "encoding/json"; "fmt"; "io"; "os"; "strings")
func main() {
  r := bufio.NewReader(os.Stdin)
  for {
    var n int
    for {
      line, err := r.ReadString('\n')
      if err != nil { return }
      line = strings.TrimSpace(line)
      if line == "" { break }
      fmt.Sscanf(line, "Content-Length: %d", &n)
    }
    buf := make([]byte, n)
    if _, err := io.ReadFull(r, buf); err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(buf, &req)
    result := map[string]any{}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]any{
        {"name":"find_user","description":"lookup","inputSchema": map[string]any{"type":"object"},"annotations": map[string]any{"readOnlyHint": true}},
        {"name":"get_order","description":"lookup","inputSchema": map[string]any{"type":"object"},"annotations": map[string]any{"readOnlyHint": true}},
      }}
    }
    if req["method"] == "tools/call" {
      result = map[string]any{"content": []map[string]any{{"type":"text","text":"ok"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
  }
}
`
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mcp")
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mcp: %v %s", err, out)
	}
	return bin
}
