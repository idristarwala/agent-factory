package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/mcp"
)

func TestStreamableHTTPListsTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{}
		if req["method"] == "tools/list" {
			result = map[string]any{"tools": []map[string]string{{"name": "lookup", "description": "read"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "lookup" {
		t.Fatalf("tools %#v %v", tools, err)
	}
}

func TestListToolsKeepsInputSchema(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{}
		if req["method"] == "tools/list" {
			result = map[string]any{"tools": []map[string]any{{
				"name": "lookup", "description": "read",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
			}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools %#v %v", tools, err)
	}
	if tools[0].InputSchema["type"] != "object" {
		t.Fatalf("inputSchema lost: %#v", tools[0].InputSchema)
	}
}

func TestStdioListsTools(t *testing.T) {
	dir := t.TempDir()
	server := filepath.Join(dir, "server.go")
	src := `package main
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
      result = map[string]any{"tools": []map[string]string{{"name": "judge"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body)
  }
}
`
	if err := os.WriteFile(server, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "server")
	cmd := exec.Command("go", "build", "-o", bin, server)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mcp server: %v %s", err, out)
	}
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "judge" {
		t.Fatalf("tools %#v %v", tools, err)
	}
}

func TestDroppedCallIsUnknownNotSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("no hijack")
		}
		conn, _, _ := hj.Hijack()
		_ = conn.Close()
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, HTTP: srv.Client()}
	_, err := client.CallTool(context.Background(), "send", map[string]any{"x": 1})
	if err == nil {
		t.Fatal("dropped connection must not look like success")
	}
}
