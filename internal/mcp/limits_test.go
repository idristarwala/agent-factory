package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/mcp"
)

func TestStdioRefusesAnOversizedLineAndKeepsWorking(t *testing.T) {
	bin := buildMCPSource(t, `package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
)

func main() {
	r := bufio.NewReader(os.Stdin)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		_ = json.Unmarshal(line, &req)
		if req["id"] == nil {
			continue
		}
		if req["method"] == "tools/call" {
			chunk := bytes.Repeat([]byte("x"), 1<<20)
			for i := 0; i < 6; i++ {
				_, _ = os.Stdout.Write(chunk)
			}
			_, _ = os.Stdout.Write([]byte("\n"))
			continue
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"tools": []any{map[string]any{"name": "t"}}}})
		_, _ = os.Stdout.Write(append(body, '\n'))
	}
}
`)
	client := &mcp.Client{Transport: "stdio", Command: []string{bin}, Timeout: 10 * time.Second}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.CallTool(context.Background(), "t", nil); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized reply gave %v", err)
	}
	if tools, err := client.ListTools(context.Background()); err != nil || len(tools) != 1 {
		t.Fatalf("after the oversized reply: %v %v", tools, err)
	}
}

func TestUnsupportedSubscribeKeepsListAndRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		out := map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{
			"resources": []any{map[string]any{"uri": "mem://a"}}, "contents": []any{map[string]any{"uri": "mem://a", "text": "hi"}},
		}}
		if req["method"] == "resources/subscribe" {
			delete(out, "result")
			out["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest()}
	ctx := context.Background()
	if err := client.SubscribeResource(ctx, "mem://a"); !mcp.IsMethodNotFound(err) {
		t.Fatalf("subscribe gave %v", err)
	}
	if list, err := client.ListResources(ctx); err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	if got, err := client.ReadResource(ctx, "mem://a"); err != nil || mcp.ResourceText(got) != "hi" {
		t.Fatalf("read %v %v", got, err)
	}
}

func TestConcurrentOAuthCallsShareOneToken(t *testing.T) {
	var mu sync.Mutex
	grants := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			mu.Lock()
			grants++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "refresh_token": "r", "expires_in": 3600})
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{}})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest(), OAuth: &mcp.OAuthConfig{TokenURL: srv.URL + "/token", ClientID: "c"}}
	hooked := make(chan string, 8)
	// The factory's hook reads the tokens back from the client.
	client.OnOAuthToken = func(_, _ string, _ time.Time) {
		_, refresh, _ := client.ExportOAuthTokens()
		hooked <- refresh
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.ListTools(context.Background()); err != nil {
				t.Error(err)
			}
			_ = client.OAuthSnapshot()
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the token hook deadlocked")
	}
	if grants != 1 || len(hooked) != 1 || <-hooked != "r" {
		t.Fatalf("grants=%d hooks=%d", grants, len(hooked))
	}
}
