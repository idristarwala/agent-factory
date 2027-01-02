package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func cliEnv(t *testing.T) func(want int, args ...string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "")
	t.Setenv("AGENT_FACTORY_DB", filepath.Join(t.TempDir(), "cli.db"))
	t.Setenv("AGENT_FACTORY_PROVIDER", "offline")
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1")
	return func(want int, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != want {
			t.Fatalf("%v exit %d, want %d: %s%s", args, code, want, stderr.String(), stdout.String())
		}
		return stdout.String() + stderr.String()
	}
}

func TestMCPOAuthCommandFinishesTheSignIn(t *testing.T) {
	cli := cliEnv(t)
	t.Setenv("AGENT_FACTORY_MASTER_KEY", strings.Repeat("ab", 32))
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "good" || r.Form.Get("code_verifier") == "" {
			t.Errorf("token request %v", r.Form)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "live-access", "refresh_token": "live-refresh", "expires_in": 3600})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{}})
	})
	f, code := openFactory(io.Discard)
	if f == nil {
		t.Fatalf("open factory exit %d", code)
	}
	defer f.Close()
	dir := t.TempDir()
	body := fmt.Sprintf(`id: signin
goal: Read records
case_definition: order
allowed_answers: [done]
authorities: {owner: [decide, policy]}
spending_limit: 5
h_max: 0.1
expert_time_limit: 10
mcp:
  - name: shop
    transport: http
    url: %[1]s/mcp
    oauth: {grant_type: authorization_code, client_id: c, authorization_url: %[1]s/authorize, token_url: %[1]s/token}
`, srv.URL)
	for name, text := range map[string]string{"domain.yaml": body, "SKILL.md": "# Shop\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The first load saves the domain and reports that a sign-in is missing.
	if _, _, err := f.LoadDomain(dir, nil); err != nil && !strings.Contains(err.Error(), "login is required") {
		t.Fatal(err)
	}

	out, in := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- signInMCP(f, "signin", "", "http://127.0.0.1:0/oauth/callback", 20*time.Second, in)
		_ = in.Close()
	}()
	buf := make([]byte, 4096)
	n, err := out.Read(buf)
	if err != nil {
		t.Fatalf("no URL printed: %v %v", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, out) }()
	link, err := url.Parse(regexp.MustCompile(`http\S+`).FindString(string(buf[:n])))
	if err != nil {
		t.Fatal(err)
	}
	get := func(state string) int {
		q := url.Values{"state": {state}, "code": {"good"}}
		resp, err := http.Get(link.Query().Get("redirect_uri") + "?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := get("forged"); got != http.StatusBadRequest {
		t.Fatalf("a forged state gave %d", got)
	}
	if got := get(link.Query().Get("state")); got != http.StatusOK {
		t.Fatalf("callback gave %d", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if token, err := f.Store.GetConnectorSecret("mcp_oauth", "signin/shop", "refresh_token"); err != nil || token != "live-refresh" {
		t.Fatalf("stored token %q %v", token, err)
	}

	if err := signInMCP(f, "signin", "shop", "http://127.0.0.1:0/cb", 20*time.Millisecond, io.Discard); err == nil || !strings.Contains(err.Error(), "no sign-in arrived") {
		t.Fatalf("an unanswered sign-in gave %v", err)
	}
	if got := cli(1, "mcp", "oauth", "--domain", "signin", "--redirect", "https://example.test/cb"); !strings.Contains(got, "loopback") {
		t.Fatal(got)
	}
}

func TestAddonPinNeedsAReviewAndNamesTheActor(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cli := cliEnv(t)
	cli(0, "load-domain", filepath.Join(root, "examples", "product-grouping"))
	out := cli(0, "addon", "install", "--path", filepath.Join(root, "examples", "addons", "price-checks"))
	var addon map[string]any
	if err := json.Unmarshal([]byte(out), &addon); err != nil {
		t.Fatal(err)
	}
	name, version := fmt.Sprint(addon["name"]), fmt.Sprint(addon["version"])
	pin := []string{"addon", "pin", "--domain", "product-grouping", "--name", name, "--version", version}
	if got := cli(1, pin...); !strings.Contains(got, "review the add-on") {
		t.Fatal(got)
	}
	cli(0, "addon", "review", "--name", name, "--version", version)
	cli(0, pin...)

	f, err := engine.Open(os.Getenv("AGENT_FACTORY_DB"), providers.NewOffline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	actors := map[string]any{}
	for _, event := range events {
		if strings.HasPrefix(event.Kind, "addon_") {
			actors[event.Kind] = event.Body["actor_id"]
		}
	}
	for _, kind := range []string{"addon_install", "addon_review", "addon_pin"} {
		if actors[kind] != "local" {
			t.Errorf("%s names actor %v", kind, actors[kind])
		}
	}
}

func TestMCPToolsNeedsOneSubject(t *testing.T) {
	cli := cliEnv(t)
	for _, args := range [][]string{{"tools"}, {"tools", "--domain", "a", "--target", "b"}, {"approve", "--domain", "a", "--digest", "d"}, {"approve", "--target", "b"}} {
		if got := cli(2, append([]string{"mcp"}, args...)...); !strings.Contains(got, "usage") {
			t.Errorf("%v: %s", args, got)
		}
	}
}
