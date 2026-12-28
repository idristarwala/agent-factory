package api_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestNamedTokenLoginAndScopeMinting(t *testing.T) {
	f, srv, token := startAPI(t, "wave-d-tokens.db")
	if err := f.RegisterPerson(model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}); err != nil {
		t.Fatal(err)
	}
	issued := post(t, token, srv.URL+"/api/tokens", map[string]any{
		"actor_id": "owner-1", "name": "named", "scopes": []string{"owner", "decide"},
	})
	raw, _ := issued["token"].(string)
	if raw == "" {
		t.Fatalf("named token missing: %#v", issued)
	}
	login := post(t, "", srv.URL+"/api/auth/login", map[string]any{"token": raw})
	if login["id"] != "owner-1" {
		t.Fatalf("named token login=%#v", login)
	}
	code, body := postStatus(t, raw, srv.URL+"/api/tokens", map[string]any{
		"actor_id": "owner-1", "name": "wider", "scopes": []string{"*"},
	})
	if code == 200 {
		t.Fatalf("scoped token minted *: %#v", body)
	}
}

func TestClerkCannotMutateGovernanceOrStreams(t *testing.T) {
	f, srv, token := startAPI(t, "wave-d-rbac.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerkToken, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	put := streamReq(t, clerkToken, http.MethodPut, srv.URL+"/api/v1/streams/events", nil, map[string]string{"Content-Type": "application/json"})
	if put.StatusCode != http.StatusForbidden && put.StatusCode != http.StatusBadRequest {
		t.Fatalf("clerk PUT stream -> %d", put.StatusCode)
	}
	_ = put.Body.Close()

	perm := post(t, token, srv.URL+"/api/standing-permissions", map[string]any{
		"domain_id": "catalog-cleanup", "case_kind": "cluster", "action": "decide",
		"configuration_min": 1, "configuration_max": 10, "error_limit": 0.2, "ends_at": "2027-01-01T00:00:00Z",
	})
	permID, _ := perm["id"].(string)
	code, _ := postStatus(t, clerkToken, srv.URL+"/api/standing-permissions/"+permID+"/withdraw", map[string]any{})
	if code == 200 {
		t.Fatal("clerk withdrew a standing permission")
	}
}

func TestConflictRecordsIncludeID(t *testing.T) {
	f, srv, token := startAPI(t, "wave-d-conflict.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	if err := f.Store.Put("conflict", "les-conflict", map[string]any{"id": "les-conflict", "rule": "ask", "ask_people": true}); err != nil {
		t.Fatal(err)
	}
	listed := get(t, token, srv.URL+"/api/conflicts")
	rows, _ := listed.([]any)
	if len(rows) == 0 {
		t.Fatal("expected conflict row")
	}
	first, _ := rows[0].(map[string]any)
	if first["id"] != "les-conflict" {
		t.Fatalf("conflict=%#v", first)
	}
}

func TestSSEHonorsLastEventID(t *testing.T) {
	_, srv, token := startAPI(t, "wave-d-sse.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{"domain_id": domainID, "item_id": "sse-1", "auto_advance": false})
	caseID := admitted["id"].(string)
	appendResp := streamReq(t, token, http.MethodPost, srv.URL+"/api/v1/streams/cases/"+caseID, []byte(`{"kind":"token_delta","text":"hi"}`), map[string]string{"Content-Type": "application/json"})
	next := appendResp.Header.Get("Stream-Next-Offset")
	_ = appendResp.Body.Close()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/streams/cases/"+caseID+"?offset=-1&live=sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", next)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil && resp == nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if bytes.Contains(raw, []byte("token_delta")) {
		t.Fatalf("Last-Event-ID replayed earlier events: %s", raw)
	}
	if !bytes.Contains(raw, []byte("id: ")) {
		t.Fatalf("SSE missing id field: %s", raw)
	}
}

func TestHTTPExtendsCannotEscapeAllowedRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "allowed")
	writeExtendsDomain(t, parent, "escaped-base", "Outside", "", "# Outside\n")
	writeExtendsDomain(t, root, "escaped-child", "Child", "..", "# Child\n")

	f, err := engine.Open(filepath.Join(t.TempDir(), "escape.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	apiSrv := api.New(f, nil)
	apiSrv.AllowedRoot = root
	srv := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(srv.Close)
	code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"path": "."})
	if code == 200 {
		t.Fatalf("extends escaped allowed root: %#v", body)
	}
}

func TestRateLimitUsesForwardedForFromLoopback(t *testing.T) {
	_, srv, _ := startAPI(t, "wave-d-limit.db")
	var last int
	for i := 0; i < 25; i++ {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/login", strings.NewReader(`{"token":"nope"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		last = resp.StatusCode
		_ = resp.Body.Close()
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("expected forwarded login rate limit, last=%d", last)
	}
}
