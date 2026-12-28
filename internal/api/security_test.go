package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestWrongMethodReturns405(t *testing.T) {
	_, srv, token := startAPI(t, "method.db")
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/decide", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/decide -> %d", resp.StatusCode)
	}
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/logout", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/auth/logout -> %d", resp2.StatusCode)
	}
}

func TestHTTPPathLoadRequiresAllowedRoot(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "root.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	apiSrv := api.New(f, nil)
	apiSrv.AllowedRoot = ""
	srv := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(srv.Close)
	dir := writeDomain(t)
	code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	if code < 300 {
		t.Fatalf("unset root should refuse path load: %d %#v", code, body)
	}
	apiSrv.AllowedRoot = os.TempDir()
	code, body = postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": filepath.Join(os.TempDir(), "..", "etc"),
	})
	if code < 300 {
		t.Fatalf("escape should refuse: %d %#v", code, body)
	}
}

func TestWebhookRequiresTimestampByDefault(t *testing.T) {
	_, srv, token := startAPI(t, "hook-ts.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	_ = post(t, token, srv.URL+"/api/domains/catalog-cleanup/triggers", map[string]any{
		"id": "hook-ts", "kind": "webhook", "enabled": true, "secret": "ts-secret",
	})
	body := []byte(`{"ok":true}`)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/domains/catalog-cleanup/triggers/webhook/hook-ts", bytes.NewReader(body))
	req.Header.Set(auth.SignatureHeader, auth.SignWebhook("ts-secret", "", body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		t.Fatal("missing timestamp must refuse")
	}
}

func TestLooseWebhookPathIsNotPublic(t *testing.T) {
	_, srv, _ := startAPI(t, "hook-path.db")
	resp, err := http.Get(srv.URL + "/api/domains/catalog-cleanup/triggers/webhook/hook/extra")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("loose webhook path must not be treated as a public webhook")
	}
}
