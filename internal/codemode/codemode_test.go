package codemode_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestEvalBatchCallsReadOnlyTools(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"tool": tool, "id": args["id"]}, nil
	}
	script := "order = call(\"lookup\", {\"id\":\"o1\"})\nresult = order"
	got, err := codemode.Eval(script, []string{"lookup"}, host, 1000)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["tool"] != "lookup" {
		t.Fatalf("value=%#v", got.Value)
	}
}

func TestEvalSupportsFloatsURLsLoopsAndChaining(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		switch tool {
		case "lookup":
			return map[string]any{"id": args["id"], "price": 9.99, "url": "https://example.com/p/1", "email": "ops@example.com"}, nil
		case "price":
			return map[string]any{"ok": true, "price": args["price"], "url": args["url"]}, nil
		default:
			return nil, fmt.Errorf("unknown tool")
		}
	}
	script := `
a = call("lookup", {"id": "sku-1", "contact": "ops@example.com", "href": "https://example.com/p/1"})
total = 0.0
for i in range(3):
    total = total + a["price"]
if a["price"] > 9.0:
    priced = call("price", {"id": a["id"], "price": a["price"], "url": a["url"]})
else:
    priced = {"ok": False}
result = {"id": a["id"], "total": total, "priced": priced, "email": a["email"]}
`
	got, err := codemode.Eval(script, []string{"lookup", "price"}, host, 5000)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["id"] != "sku-1" {
		t.Fatalf("chaining failed: %#v", got.Value)
	}
	if fmt.Sprint(value["email"]) != "ops@example.com" {
		t.Fatalf("email=%#v", value["email"])
	}
	priced, _ := value["priced"].(map[string]any)
	if priced["ok"] != true {
		t.Fatalf("conditional call failed: %#v", priced)
	}
}

func TestEvalRefusesNetworkAndFilesystem(t *testing.T) {
	_, err := codemode.Eval("x = load(\"os\", \"open\")\nresult = x", []string{"lookup"}, nil, 1000)
	if err == nil {
		t.Fatal("expected load refusal")
	}
	_, err = codemode.Eval("result = open(\"/etc/passwd\")", []string{"lookup"}, nil, 1000)
	if err == nil {
		t.Fatal("expected open refusal")
	}
}

func TestEvalRefusesUnregisteredTool(t *testing.T) {
	_, err := codemode.Eval("x = call(\"write\", {})\nresult = x", []string{"lookup"}, func(string, map[string]any) (any, error) {
		return nil, nil
	}, 1000)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("err=%v", err)
	}
}

func TestJSONBatchEnforcesCallCap(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"ok": true}, nil
	}
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < codemode.DefaultMaxCallCount+1; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"tool":"lookup","args":{"id":"%d"}}`, i)
	}
	b.WriteString("]")
	_, err := codemode.Eval(b.String(), []string{"lookup"}, host, 100)
	if err == nil || !strings.Contains(err.Error(), "tool calls") {
		t.Fatalf("expected call cap, err=%v", err)
	}
}

func TestStarlarkLoopEnforcesCallCap(t *testing.T) {
	n := 0
	host := func(tool string, args map[string]any) (any, error) {
		n++
		return map[string]any{"n": n}, nil
	}
	script := `
for i in range(40):
    call("lookup", {"id": str(i)})
result = True
`
	_, err := codemode.Eval(script, []string{"lookup"}, host, 10000)
	if err == nil || !strings.Contains(err.Error(), "tool calls") {
		t.Fatalf("expected call cap, err=%v calls=%d", err, n)
	}
}

func TestSandboxTimeoutAndStepCap(t *testing.T) {
	start := time.Now()
	_, err := codemode.Run(context.Background(), "for i in range(100000000):\n    pass\nresult = 1", []string{"lookup"}, nil, codemode.Limits{
		Timeout: 400 * time.Millisecond, CPUSeconds: 1, MemoryMB: 32, MaxSteps: 2000,
	})
	if err == nil {
		t.Fatal("expected timeout or step cap")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("sandbox ran too long: %s", time.Since(start))
	}
}

func TestSandboxInProcessRoundTrip(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"ok": true, "tool": tool}, nil
	}
	got, err := codemode.Run(context.Background(), "row = call(\"lookup\", {\"id\":\"1\"})\nresult = row", []string{"lookup"}, host, codemode.Limits{
		Timeout: 2 * time.Second, CPUSeconds: 2, MemoryMB: 32,
	})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["ok"] != true {
		t.Fatalf("value=%#v", got.Value)
	}
}

func TestLegacyLetReturnStillRuns(t *testing.T) {
	host := func(tool string, args map[string]any) (any, error) {
		return map[string]any{"tool": tool, "id": args["id"]}, nil
	}
	got, err := codemode.Eval("let order = call(\"lookup\", {\"id\":\"o1\"})\nreturn order", []string{"lookup"}, host, 1000)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if value["tool"] != "lookup" {
		t.Fatalf("value=%#v", got.Value)
	}
}
