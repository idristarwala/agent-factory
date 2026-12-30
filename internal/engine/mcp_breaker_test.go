package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestRepeatedToolListAgainstServerWithoutResourcesKeepsBreakerClosed(t *testing.T) {
	bin := buildToolsOnlyEngineMCP(t)
	f, err := Open(filepath.Join(t.TempDir(), "mcp-breaker.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.Define(DefineInput{
		DomainID: "mcp-breaker", Goal: "call tools", CaseDefinition: "item",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities:   map[string][]string{"owner": {"decide"}},
		People:        []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:         "x",
		ReadOnlyTools: []string{"lookup"},
		MCP:           []domains.MCPServer{{Name: "tools", Transport: "stdio", Command: bin, ReadOnlyTools: []string{"lookup"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	breaker := providers.DefaultBreaker("mcp:" + bin)
	for i := 0; i < 8; i++ {
		tools, listErr := f.loopTools(d, nil)
		if listErr != nil {
			t.Fatalf("tool list %d: %v", i, listErr)
		}
		found := false
		for _, tool := range tools {
			if tool.Name == "lookup" {
				found = true
			}
		}
		if !found {
			t.Fatalf("lookup missing on tool-list build %d: %#v", i, tools)
		}
		_ = f.mcpResourceTools(d)
	}
	sess, err := f.ensureMCP(d)
	if err != nil || sess == nil || len(sess.clients) == 0 || sess.clients[0] == nil {
		t.Fatalf("mcp session %#v %v", sess, err)
	}
	got, callErr := sess.clients[0].CallTool(context.Background(), "lookup", map[string]any{"id": "1"})
	if callErr != nil || got == nil {
		t.Fatalf("tool call after repeated probes %#v %v", got, callErr)
	}
	if stats := breaker.Stats(); stats.State != providers.BreakerClosed {
		t.Fatalf("breaker opened after repeated resources/list probes: %#v", stats)
	}
}

func buildToolsOnlyEngineMCP(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "server.go")
	body := `package main
import ("bufio"; "encoding/json"; "os")
func main() {
  r := bufio.NewReader(os.Stdin)
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["id"] == nil { continue }
    method, _ := req["method"].(string)
    if method == "resources/list" || method == "resources/read" || method == "prompts/list" {
      body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "error": map[string]any{"code": -32601, "message": "Method not found: " + method}})
      _, _ = os.Stdout.Write(append(body, '\n'))
      continue
    }
    result := map[string]any{}
    if method == "tools/list" {
      result = map[string]any{"tools": []map[string]any{{"name": "lookup", "annotations": map[string]any{"readOnlyHint": true}}}}
    }
    if method == "tools/call" {
      result = map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "tools-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mcp server: %v %s", err, out)
	}
	return bin
}
