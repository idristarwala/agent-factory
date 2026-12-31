package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/mcp"
)

func TestStdioAllowlistUnixAndWindows(t *testing.T) {
	unix := mcp.StdioAllowlist("linux")
	windows := mcp.StdioAllowlist("windows")
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "LANG"} {
		if !containsName(unix, name) {
			t.Fatalf("unix allowlist missing %s: %v", name, unix)
		}
	}
	for _, name := range []string{"PATH", "TEMP", "SystemRoot", "USERPROFILE"} {
		if !containsName(windows, name) {
			t.Fatalf("windows allowlist missing %s: %v", name, windows)
		}
	}
	for _, banned := range []string{"OPENROUTER_API_KEY", "AGENT_FACTORY_MASTER_KEY", "DATABASE_URL", "OPENAI_API_KEY"} {
		if containsName(unix, banned) || containsName(windows, banned) {
			t.Fatalf("allowlist includes secret %s", banned)
		}
	}
}

func TestResolveDeclaredEnvSecretRefs(t *testing.T) {
	lookup := func(name string) (string, bool) {
		if name == "AGENT_FACTORY_SOURCE_SECRET_CATALOG" {
			return "catalog-secret", true
		}
		return "", false
	}
	got, err := mcp.ResolveDeclaredEnv(map[string]string{
		"CATALOG_TOKEN": "${secret:AGENT_FACTORY_SOURCE_SECRET_CATALOG}",
		"PLAIN":         "literal",
	}, true, lookup)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "CATALOG_TOKEN=catalog-secret") || !strings.Contains(joined, "PLAIN=literal") {
		t.Fatalf("resolved %#v", got)
	}
	if _, err := mcp.ResolveDeclaredEnv(map[string]string{
		"TOKEN": "${secret:OPENROUTER_API_KEY}",
	}, true, lookup); err == nil {
		t.Fatal("HTTP-loaded secret OPENROUTER_API_KEY should be refused")
	}
	if _, err := mcp.ResolveDeclaredEnv(map[string]string{
		"TOKEN": "${secret:MISSING_SECRET}",
	}, false, lookup); err == nil {
		t.Fatal("unset secret should fail")
	}
	if _, err := mcp.ResolveDeclaredEnv(map[string]string{
		"FOO-BAR": "x",
	}, false, lookup); err == nil {
		t.Fatal("invalid env name should fail")
	}
	if _, err := mcp.ResolveDeclaredEnv(map[string]string{
		"ld_preload": "/tmp/x.so",
	}, true, lookup); err == nil {
		t.Fatal("HTTP-loaded LD_PRELOAD should be refused")
	}
	if _, err := mcp.ResolveDeclaredEnv(map[string]string{
		"PYTHONPATH": "tools",
	}, false, lookup); err != nil {
		t.Fatalf("operator PYTHONPATH should be allowed: %v", err)
	}
}

func TestStdioChildDoesNotInheritFactorySecrets(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "or-secret-value")
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "master-secret-value")
	t.Setenv("DATABASE_URL", "postgres://secret-dsn")
	t.Setenv("MCP_DECLARED_VALUE", "declared-ok")
	bin := buildEnvDumpMCP(t)
	client := &mcp.Client{
		Transport: "stdio",
		Command:   []string{bin},
		Env:       []string{"MCP_DECLARED_VALUE=declared-ok"},
	}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	env := dumpChildEnv(t, client)
	for _, key := range []string{"OPENROUTER_API_KEY", "AGENT_FACTORY_MASTER_KEY", "DATABASE_URL"} {
		if _, ok := lookupEnvMap(env, key); ok {
			t.Fatalf("stdio child inherited %s: %#v", key, env)
		}
	}
	if got, _ := lookupEnvMap(env, "MCP_DECLARED_VALUE"); got != "declared-ok" {
		t.Fatalf("declared env missing: %#v", env)
	}
	if runtime.GOOS == "windows" {
		if _, ok := lookupEnvMap(env, "SystemRoot"); !ok {
			if _, ok := lookupEnvMap(env, "SYSTEMROOT"); !ok {
				t.Fatalf("windows child missing SystemRoot: %#v", env)
			}
		}
	} else if _, ok := lookupEnvMap(env, "PATH"); !ok && os.Getenv("PATH") != "" {
		t.Fatalf("unix child missing PATH: %#v", env)
	}
}

func TestStdioInheritEnvOptInLogsWarningAndPassesHostEnv(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "or-secret-value")
	bin := buildEnvDumpMCP(t)
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}, InheritEnv: true}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	env := dumpChildEnv(t, client)
	if got, _ := lookupEnvMap(env, "OPENROUTER_API_KEY"); got != "or-secret-value" {
		t.Fatalf("inherit_env child missing host secret: %#v", env)
	}
	if !strings.Contains(logs.String(), "inherit_env is set") {
		t.Fatalf("expected inherit_env warning, got %q", logs.String())
	}
}

func dumpChildEnv(t *testing.T, client *mcp.Client) map[string]string {
	t.Helper()
	raw, err := client.CallTool(context.Background(), "dump_env", map[string]any{})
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
	return env
}

func lookupEnvMap(env map[string]string, name string) (string, bool) {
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

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func buildEnvDumpMCP(t *testing.T) string {
	t.Helper()
	src := `package main
import ("bufio"; "encoding/json"; "os"; "strings")
func main() {
  r := bufio.NewReader(os.Stdin)
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["id"] == nil { continue }
    result := map[string]any{}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]string{{"name": "dump_env"}}}
    }
    if req["method"] == "tools/call" {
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
	return buildMCPSource(t, src)
}
