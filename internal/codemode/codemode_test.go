package codemode_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestMain(m *testing.M) {
	if codemode.MaybeChild(os.Args[1:]) {
		os.Exit(codemode.ChildMain())
	}
	os.Exit(m.Run())
}

func TestEvalBatchCallsReadOnlyTools(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"tool": tool, "id": args["id"]}, nil
	}
	script := "let order = call(\"lookup\", {\"id\":\"o1\"})\nreturn order"
	got, err := codemode.Eval(script, []string{"lookup"}, host, 100)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["tool"] != "lookup" {
		t.Fatalf("value=%#v", got.Value)
	}
}

func TestEvalRefusesNetworkAndFilesystem(t *testing.T) {
	_, err := codemode.Eval("let x = open(\"/etc/passwd\")\nreturn x", []string{"lookup"}, nil, 10)
	if err == nil || !strings.Contains(err.Error(), "filesystem") {
		t.Fatalf("err=%v", err)
	}
	_, err = codemode.Eval("let x = fetch(\"https://example.com\")\nreturn x", []string{"lookup"}, nil, 10)
	if err == nil {
		t.Fatal("expected network refusal")
	}
}

func TestEvalRefusesUnregisteredTool(t *testing.T) {
	_, err := codemode.Eval("let x = call(\"write\", {})\nreturn x", []string{"lookup"}, func(string, map[string]any) (any, error) {
		return nil, nil
	}, 10)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("err=%v", err)
	}
}

func TestSandboxTimeoutAndCPUCap(t *testing.T) {
	t.Setenv("AGENT_FACTORY_CODEMODE_SPIN", "1")
	start := time.Now()
	_, err := codemode.Run(context.Background(), "return 1", []string{"lookup"}, nil, codemode.Limits{
		Timeout: 400 * time.Millisecond, CPUSeconds: 1, MemoryMB: 2048,
	})
	if err == nil {
		t.Fatal("expected timeout or cpu kill")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("sandbox ran too long: %s", time.Since(start))
	}
}

func TestSandboxSubprocessRoundTrip(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"ok": true, "tool": tool}, nil
	}
	got, err := codemode.Run(context.Background(), "let row = call(\"lookup\", {\"id\":\"1\"})\nreturn row", []string{"lookup"}, host, codemode.Limits{
		Timeout: 2 * time.Second, CPUSeconds: 2, MemoryMB: 2048,
	})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["ok"] != true {
		t.Fatalf("value=%#v", got.Value)
	}
}
