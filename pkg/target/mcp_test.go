package target_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/pkg/target"
)

func TestMCPHTTPTargetAppliesApprovedChange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		method, _ := req["method"].(string)
		id := req["id"]
		result := map[string]any{}
		switch method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "stub"}}
		case "tools/call":
			params, _ := req["params"].(map[string]any)
			name, _ := params["name"].(string)
			switch name {
			case "read_state":
				result = map[string]any{"content": []map[string]any{{"type": "text", "text": `{"group":"old"}`}}}
			case "lookup_change":
				result = map[string]any{"content": []map[string]any{{"type": "text", "text": `{"applied":true,"proof":"mcp lookup"}`}}}
			default:
				result = map[string]any{"content": []map[string]any{{"type": "text", "text": `{"applied":true,"proof":"mcp applied"}`}}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}))
	defer srv.Close()

	policy := egress.LoopbackForTest()
	tgt, err := target.NewMCP(target.MCPConfig{
		Options: target.Options{Egress: &policy},
		Name:    "mcp-apply", Transport: "http", URL: srv.URL, Tool: "apply_change",
		StateTool: "read_state", LookupTool: "lookup_change",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tgt.Close()
	state, err := tgt.ReadState()
	if err != nil {
		t.Fatal(err)
	}
	if state["group"] != "old" {
		t.Fatalf("state=%v", state)
	}
	sent := tgt.Send("k1", map[string]any{"group": "new"}, nil)
	if sent.Applied == nil || !*sent.Applied {
		t.Fatalf("send=%#v", sent)
	}
	found := tgt.Lookup("k1")
	if found == nil || found.Applied == nil || !*found.Applied {
		t.Fatalf("lookup=%#v", found)
	}
}
