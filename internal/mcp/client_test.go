package mcp_test

import (
	"context"
	"encoding/json"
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
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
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
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest()}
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
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest()}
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
	bin := buildNewlineMCP(t, false)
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

func TestStdioSendsInitializedNotification(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "initialized")
	bin := buildNewlineMCPWithMarker(t, marker)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stdio connect must send notifications/initialized")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStdioTimeoutDoesNotDeadlock(t *testing.T) {
	bin := buildNewlineMCP(t, true)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}, Timeout: 200 * time.Millisecond}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := client.ListTools(ctx)
	if err == nil {
		t.Fatal("expected timeout")
	}
	done := make(chan error, 1)
	go func() {
		_, callErr := client.ListTools(context.Background())
		done <- callErr
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed-out stdio call left the client mutex stuck")
	}
}

func TestHTTPCapturesSessionID(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	var deleted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deleted = r.Header.Get("Mcp-Session-Id") == "sess-42"
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mu.Lock()
		seen = append(seen, r.Header.Get("Mcp-Session-Id"))
		mu.Unlock()
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["method"] == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sess-42")
		}
		if req["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		if req["method"] == "tools/list" {
			result = map[string]any{"tools": []map[string]string{{"name": "lookup"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "streamable-http", URL: srv.URL, Egress: egress.LoopbackForTest()}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 {
		t.Fatalf("calls=%v", seen)
	}
	if seen[0] != "" {
		t.Fatalf("initialize should not send a session yet: %v", seen)
	}
	for _, got := range seen[1:] {
		if got != "sess-42" {
			t.Fatalf("missing Mcp-Session-Id on later calls: %v", seen)
		}
	}
	if !deleted {
		t.Fatal("Close must HTTP DELETE with Mcp-Session-Id")
	}
}

func TestHTTPErrorStatusIsReturned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream unavailable")
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, HTTP: srv.Client()}
	_, err := client.CallTool(context.Background(), "send", map[string]any{"x": 1})
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
}

func TestHTTPSSEReturnsWithoutWaitingForClose(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("expected flusher")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		result := map[string]any{}
		if req["method"] == "tools/list" {
			result = map[string]any{"tools": []map[string]string{{"name": "lookup"}}}
		}
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		_, _ = io.WriteString(w, "event: message\ndata: "+string(payload)+"\n\n")
		flusher.Flush()
		select {
		case <-release:
		case <-time.After(4 * time.Second):
		}
	}))
	defer srv.Close()
	defer close(release)
	client := &mcp.Client{Transport: "streamable-http", URL: srv.URL, HTTP: srv.Client(), Timeout: 2 * time.Second}
	done := make(chan error, 1)
	go func() {
		if err := client.Connect(context.Background()); err != nil {
			done <- err
			return
		}
		tools, err := client.ListTools(context.Background())
		if err != nil {
			done <- err
			return
		}
		if len(tools) != 1 || tools[0].Name != "lookup" {
			done <- errString("unexpected tools")
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSE parser blocked on an open stream")
	}
}

func TestStdioRepliesToPingAndKeepsStderr(t *testing.T) {
	src := `package main
import ("bufio"; "encoding/json"; "os")
func main() {
  _, _ = os.Stderr.Write([]byte("boot warning\n"))
  r := bufio.NewReader(os.Stdin)
  pinged := false
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["method"] == "initialize" {
      body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": map[string]any{}})
      _, _ = os.Stdout.Write(append(body, '\n'))
      ping, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": 99, "method": "ping"})
      _, _ = os.Stdout.Write(append(ping, '\n'))
      note, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","method":"notifications/progress","params": map[string]any{"n": 1}})
      _, _ = os.Stdout.Write(append(note, '\n'))
      continue
    }
    if req["id"] == float64(99) || req["id"] == 99 {
      pinged = true
      continue
    }
    if req["id"] == nil { continue }
    result := map[string]any{"pong": pinged}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]string{{"name": "judge"}}, "pong": pinged}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	bin := buildMCPSource(t, src)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(2 * time.Second)
	var raw any
	for {
		var err error
		raw, err = client.Call(context.Background(), "tools/list", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		doc, _ := raw.(map[string]any)
		if doc["pong"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server ping was not answered: %#v", raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(client.Stderr(), "boot warning") {
		t.Fatalf("stderr ring=%q", client.Stderr())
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

type errString string

func (e errString) Error() string { return string(e) }

func buildNewlineMCP(t *testing.T, hangOnList bool) string {
	t.Helper()
	hang := "false"
	if hangOnList {
		hang = "true"
	}
	src := `package main
import ("bufio"; "encoding/json"; "os"; "time")
func main() {
  hang := ` + hang + `
  r := bufio.NewReader(os.Stdin)
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["id"] == nil { continue }
    if hang && req["method"] == "tools/list" {
      time.Sleep(30 * time.Second)
      return
    }
    result := map[string]any{}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]string{{"name": "judge"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	return buildMCPSource(t, src)
}

func buildNewlineMCPWithMarker(t *testing.T, marker string) string {
	t.Helper()
	src := `package main
import ("bufio"; "encoding/json"; "os")
func main() {
  r := bufio.NewReader(os.Stdin)
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["method"] == "notifications/initialized" {
      _ = os.WriteFile(` + jsonQuote(marker) + `, []byte("ok"), 0o644)
      continue
    }
    if req["id"] == nil { continue }
    result := map[string]any{}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]string{{"name": "judge"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	return buildMCPSource(t, src)
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func buildMCPSource(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	server := filepath.Join(dir, "server.go")
	if err := os.WriteFile(server, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "server")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, server)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mcp server: %v %s", err, out)
	}
	return bin
}
