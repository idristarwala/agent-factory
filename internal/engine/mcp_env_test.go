package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestFactoryStdioMCPHidesHostSecretsAndPassesDeclaredEnv(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "or-secret-value")
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "master-secret-value")
	t.Setenv("DATABASE_URL", "postgres://secret-dsn")
	t.Setenv("AGENT_FACTORY_SOURCE_SECRET_CATALOG", "catalog-secret")
	bin := buildEngineEnvDumpMCP(t)
	f, err := Open(filepath.Join(t.TempDir(), "mcp-env.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.Define(DefineInput{
		DomainID: "mcp-env", Goal: "call tools", CaseDefinition: "item",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities:   map[string][]string{"owner": {"decide"}},
		People:        []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:         "x",
		ReadOnlyTools: []string{"dump_env"},
		MCP: []domains.MCPServer{{
			Name: "tools", Transport: "stdio", Command: bin, ReadOnlyTools: []string{"dump_env"},
			Env: map[string]string{
				"CATALOG_TOKEN": "${secret:AGENT_FACTORY_SOURCE_SECRET_CATALOG}",
				"PLAIN_FLAG":    "yes",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.loopTools(d, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := f.ensureMCP(d)
	if err != nil || sess == nil || len(sess.clients) == 0 || sess.clients[0] == nil {
		t.Fatalf("mcp session %#v %v", sess, err)
	}
	raw, err := sess.clients[0].CallTool(context.Background(), "dump_env", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	text, isError := mcp.FormatToolResult(raw)
	if isError {
		t.Fatalf("dump_env error: %s", text)
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("dump_env payload %q: %v", text, err)
	}
	for _, key := range []string{"OPENROUTER_API_KEY", "AGENT_FACTORY_MASTER_KEY", "DATABASE_URL"} {
		if _, ok := lookupDumpEnv(env, key); ok {
			t.Fatalf("factory stdio child inherited %s", key)
		}
	}
	if got, _ := lookupDumpEnv(env, "CATALOG_TOKEN"); got != "catalog-secret" {
		t.Fatalf("declared env missing: %#v", env)
	}
	if got, _ := lookupDumpEnv(env, "PLAIN_FLAG"); got != "yes" {
		t.Fatalf("declared env missing: %#v", env)
	}
	if got, _ := lookupDumpEnv(env, "AGENT_FACTORY_LEASE_TOKEN"); got == "" {
		t.Fatalf("lease token missing: %#v", env)
	}
}

func TestHTTPDefineRefusesMCPInheritEnvAndSecretRefs(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "mcp-env-http.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	base := DefineInput{
		CallerID: "owner-1", FromHTTP: true, DomainID: "http-mcp-env", Goal: "x", CaseDefinition: "c",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:       "x",
	}
	inherit := base
	inherit.MCP = []domains.MCPServer{{
		Name: "remote", Transport: "http", URL: "https://mcp.example/mcp", InheritEnv: true,
	}}
	if _, _, err := f.Define(inherit); err == nil {
		t.Fatal("HTTP MCP inherit_env should be refused")
	}
	secret := base
	secret.DomainID = "http-mcp-secret"
	secret.MCP = []domains.MCPServer{{
		Name: "remote", Transport: "http", URL: "https://mcp.example/mcp",
		Env: map[string]string{"TOKEN": "${secret:OPENROUTER_API_KEY}"},
	}}
	if _, _, err := f.Define(secret); err == nil {
		t.Fatal("HTTP MCP env secret OPENROUTER_API_KEY should be refused")
	}
	t.Setenv("AGENT_FACTORY_MCP_COMMAND_ALLOWLIST", "catalog-mcp")
	preload := base
	preload.DomainID = "http-mcp-stdio-env"
	preload.MCP = []domains.MCPServer{{
		Name: "catalog", Transport: "stdio", Command: "catalog-mcp",
		Env: map[string]string{"LD_PRELOAD": "/tmp/evil.so"},
	}}
	if _, _, err := f.Define(preload); err == nil {
		t.Fatal("HTTP stdio MCP env LD_PRELOAD should be refused")
	}
}

func TestInheritEnvDropsConfiguredConnectorSecrets(t *testing.T) {
	t.Setenv("MCP_TOKEN_FROM_HOST", "raw-token")
	t.Setenv("OPENROUTER_API_KEY", "or-secret-value")
	bin := buildEngineEnvDumpMCP(t)
	dir := t.TempDir()
	body := fmt.Sprintf(`id: mcp-inherit-drop
goal: call tools
case_definition: item
allowed_answers: [ok]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
read_only_tools: [dump_env]
mcp:
  - name: tools
    transport: stdio
    command: %q
    token_env: MCP_TOKEN_FROM_HOST
    inherit_env: true
    read_only_tools: [dump_env]
`, bin)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# MCP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(filepath.Join(t.TempDir(), "mcp-inherit-drop.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.loopTools(d, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := f.ensureMCP(d)
	if err != nil || sess == nil || len(sess.clients) == 0 || sess.clients[0] == nil {
		t.Fatalf("mcp session %#v %v", sess, err)
	}
	raw, err := sess.clients[0].CallTool(context.Background(), "dump_env", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	text, isError := mcp.FormatToolResult(raw)
	if isError {
		t.Fatalf("dump_env error: %s", text)
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("dump_env payload %q: %v", text, err)
	}
	if _, ok := lookupDumpEnv(env, "MCP_TOKEN_FROM_HOST"); ok {
		t.Fatalf("inherit_env child received TokenEnv: %#v", env)
	}
	if got, _ := lookupDumpEnv(env, "OPENROUTER_API_KEY"); got != "or-secret-value" {
		t.Fatalf("inherit_env child missing host env: %#v", env)
	}
}

func buildEngineEnvDumpMCP(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "server.go")
	body := `package main
import ("bufio"; "encoding/json"; "os"; "strings")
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
      result = map[string]any{"tools": []map[string]any{{"name": "dump_env", "annotations": map[string]any{"readOnlyHint": true}}}}
    }
    if method == "tools/call" {
      env := map[string]string{}
      for _, pair := range os.Environ() {
        name, value, _ := strings.Cut(pair, "=")
        env[name] = value
      }
      payload, _ := json.Marshal(env)
      result = map[string]any{"content": []map[string]any{{"type": "text", "text": string(payload)}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "env-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mcp server: %v %s", err, out)
	}
	return bin
}

func lookupDumpEnv(env map[string]string, name string) (string, bool) {
	if value, ok := env[name]; ok {
		return value, true
	}
	if runtime.GOOS != "windows" {
		return "", false
	}
	for key, value := range env {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}
