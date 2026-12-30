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
	"github.com/idristarwala/agent-factory/internal/providers"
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

func TestMCPResourcesPromptsAndBearerAuth(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sawAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{}
		switch req["method"] {
		case "resources/list":
			result = map[string]any{"resources": []map[string]any{{"uri": "file://catalog.json", "name": "catalog"}}}
		case "resources/read":
			result = map[string]any{"contents": []map[string]any{{"uri": "file://catalog.json", "text": `{"sku":"A1"}`}}}
		case "prompts/get":
			result = map[string]any{"messages": []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "group items"}}}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]string{{"name": "lookup"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, Token: "mcp-secret", Egress: egress.LoopbackForTest()}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	resources, err := client.ListResources(context.Background())
	if err != nil || len(resources) != 1 || resources[0].URI != "file://catalog.json" {
		t.Fatalf("resources %#v %v", resources, err)
	}
	contents, err := client.ReadResource(context.Background(), "file://catalog.json")
	if err != nil || mcp.ResourceText(contents) != `{"sku":"A1"}` {
		t.Fatalf("read %#v %v", contents, err)
	}
	prompt, err := client.GetPrompt(context.Background(), "group", nil)
	if err != nil || prompt == nil {
		t.Fatalf("prompt %#v %v", prompt, err)
	}
	if sawAuth != "Bearer mcp-secret" {
		t.Fatalf("auth=%q", sawAuth)
	}
}

func TestMCPOAuthClientCredentialsAndRefresh(t *testing.T) {
	var tokenCalls int
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		_ = r.ParseForm()
		if r.Form.Get("grant_type") == "" {
			t.Errorf("oauth form %#v", r.Form)
		}
		if r.Form.Get("code_challenge") != "" || r.Form.Get("code_verifier") != "" || r.Form.Get("code_challenge_method") != "" {
			t.Errorf("client_credentials/refresh_token must not send PKCE: %#v", r.Form)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + r.Form.Get("grant_type"), "refresh_token": "ref-1", "expires_in": 3600, "token_type": "Bearer"})
	}))
	defer tokenSrv.Close()
	var sawAuth string
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sawAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{}})
	}))
	defer mcpSrv.Close()
	client := &mcp.Client{
		Transport: "http", URL: mcpSrv.URL, Egress: egress.LoopbackForTest(),
		OAuth: &mcp.OAuthConfig{TokenURL: tokenSrv.URL, ClientID: "factory", ClientSecret: "s3cret", Scopes: []string{"mcp"}},
	}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer tok-client_credentials" {
		t.Fatalf("auth=%q calls=%d", sawAuth, tokenCalls)
	}
}

func TestStdioRestartsAfterCrashAndHonorsListChanged(t *testing.T) {
	bin := buildCrashAndNotifyMCP(t)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("first list %#v %v", tools, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !client.ToolsChanged() {
		time.Sleep(20 * time.Millisecond)
	}
	if !client.ToolsChanged() {
		t.Fatal("expected tools/list_changed")
	}
	client.ClearToolsChanged()
	crashDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(crashDeadline) && !client.StdioCrashed() {
		time.Sleep(5 * time.Millisecond)
	}
	if !client.StdioCrashed() {
		t.Fatal("expected stdio crash after list_changed")
	}
	tools, err = client.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "judge" {
		t.Fatalf("after crash restart %#v %v", tools, err)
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
	// Another goroutine copies stderr, so it can finish after the replies.
	for !strings.Contains(client.Stderr(), "boot warning") {
		if time.Now().After(deadline) {
			t.Fatalf("stderr ring=%q", client.Stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnsupportedResourcesListDoesNotOpenBreaker(t *testing.T) {
	bin := buildToolsOnlyMCP(t)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	breaker := providers.DefaultBreaker("mcp:" + bin)
	for i := 0; i < 8; i++ {
		resources, err := client.ListResources(context.Background())
		if err != nil {
			t.Fatalf("resources/list probe %d: %v", i, err)
		}
		if len(resources) != 0 {
			t.Fatalf("expected no resources, got %#v", resources)
		}
		tools, err := client.ListTools(context.Background())
		if err != nil || len(tools) != 1 || tools[0].Name != "lookup" {
			t.Fatalf("tools after probe %d: %#v %v", i, tools, err)
		}
	}
	got, err := client.CallTool(context.Background(), "lookup", map[string]any{"id": "1"})
	if err != nil || got == nil {
		t.Fatalf("tool call %#v %v", got, err)
	}
	if stats := breaker.Stats(); stats.State != providers.BreakerClosed {
		t.Fatalf("breaker opened after unsupported resources/list: %#v", stats)
	}
}

func TestMCPTransportFailuresStillOpenBreaker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("upstream unavailable"))
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest()}
	breaker := providers.DefaultBreaker("mcp:" + srv.URL)
	var last error
	for i := 0; i < 5; i++ {
		_, last = client.Call(context.Background(), "tools/list", map[string]any{})
		if last == nil {
			t.Fatal("expected transport failure")
		}
	}
	_, err := client.Call(context.Background(), "tools/list", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "circuit breaker") {
		t.Fatalf("expected open breaker after transport failures, last=%v next=%v stats=%#v", last, err, breaker.Stats())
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

func buildCrashAndNotifyMCP(t *testing.T) string {
	t.Helper()
	src := `package main
import ("bufio"; "encoding/json"; "os")
func main() {
  r := bufio.NewReader(os.Stdin)
  listed := 0
  for {
    line, err := r.ReadBytes('\n')
    if err != nil { return }
    var req map[string]any
    _ = json.Unmarshal(line, &req)
    if req["id"] == nil { continue }
    result := map[string]any{}
    if req["method"] == "tools/list" {
      listed++
      result = map[string]any{"tools": []map[string]string{{"name": "judge"}}}
      body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
      _, _ = os.Stdout.Write(append(body, '\n'))
      note, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","method":"notifications/tools/list_changed"})
      _, _ = os.Stdout.Write(append(note, '\n'))
      if listed == 1 { os.Exit(1) }
      continue
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	return buildMCPSource(t, src)
}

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

func buildToolsOnlyMCP(t *testing.T) string {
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
    if req["id"] == nil { continue }
    if req["method"] == "resources/list" || req["method"] == "resources/read" || req["method"] == "prompts/list" {
      body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "error": map[string]any{"code": -32601, "message": "Method not found: " + req["method"].(string)}})
      _, _ = os.Stdout.Write(append(body, '\n'))
      continue
    }
    result := map[string]any{}
    if req["method"] == "tools/list" {
      result = map[string]any{"tools": []map[string]any{{"name": "lookup", "annotations": map[string]any{"readOnlyHint": true}}}}
    }
    if req["method"] == "tools/call" {
      result = map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}}
    }
    body, _ := json.Marshal(map[string]any{"jsonrpc":"2.0","id": req["id"], "result": result})
    _, _ = os.Stdout.Write(append(body, '\n'))
  }
}
`
	return buildMCPSource(t, src)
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
