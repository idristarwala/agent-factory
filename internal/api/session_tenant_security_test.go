package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestDecideTokenLoginCannotGainOwnerActions(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, owner := startAPIOn(t, item.dsn)
			if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"owner", "clerk"}}); err != nil {
				t.Fatal(err)
			}
			issued, err := f.IssueNamedToken(ownerID(owner, f), "clerk-1", "decide-only", []string{"decide"}, "")
			if err != nil {
				t.Fatal(err)
			}
			cookie := loginCookie(t, srv.URL, issued.Token)
			if code := cookieStatus(t, srv.URL+"/api/cases", cookie); code != http.StatusOK {
				t.Fatalf("decide session GET /api/cases -> %d", code)
			}
			if code := cookieStatus(t, srv.URL+"/api/actors", cookie); code != http.StatusForbidden {
				t.Fatalf("decide session GET /api/actors -> %d, want 403", code)
			}
			if code := bearerGetStatus(t, srv.URL+"/api/actors", issued.Token); code != http.StatusForbidden {
				t.Fatalf("decide bearer GET /api/actors -> %d, want 403", code)
			}
		})
	}
}

func TestRevokedFullAccessTokenEndsItsSession(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, owner := startAPIOn(t, item.dsn)
			if err := f.RegisterPerson(model.Person{ID: "owner-2", Name: "Owner Two", Authorities: []string{"owner"}}); err != nil {
				t.Fatal(err)
			}
			for _, scopes := range [][]string{{"*"}, nil} {
				issued, err := f.IssueNamedToken(ownerID(owner, f), "owner-2", "full", scopes, "")
				if err != nil {
					t.Fatal(err)
				}
				cookie := loginCookie(t, srv.URL, issued.Token)
				if code := cookieStatus(t, srv.URL+"/api/actors", cookie); code != http.StatusOK {
					t.Fatalf("full session before revoke scopes=%v -> %d", scopes, code)
				}
				if _, err := f.RevokeToken(ownerID(owner, f), issued.ID); err != nil {
					t.Fatal(err)
				}
				if code := cookieStatus(t, srv.URL+"/api/actors", cookie); code != http.StatusUnauthorized {
					t.Fatalf("revoked full token session scopes=%v -> %d, want 401", scopes, code)
				}
			}
			expiring, err := f.IssueNamedToken(ownerID(owner, f), "owner-2", "expiring", []string{"*"}, "2026-01-02T00:00:00Z")
			if err != nil {
				t.Fatal(err)
			}
			cookie := loginCookie(t, srv.URL, expiring.Token)
			frozen, ok := f.Clock.(*clock.Frozen)
			if !ok {
				t.Fatal("expected frozen clock")
			}
			frozen.Advance(48 * time.Hour)
			if code := cookieStatus(t, srv.URL+"/api/actors", cookie); code != http.StatusUnauthorized {
				t.Fatalf("expired full token session -> %d, want 401", code)
			}
		})
	}
}

func TestTenantScopedSessionStaysInTenant(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, _ := startAPIOn(t, item.dsn)
			tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
			if err := tenant.RegisterPerson(model.Person{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner"}}); err != nil {
				t.Fatal(err)
			}
			tok, err := tenant.IssueNamedToken("", "owner-a", "owner", []string{"owner", "decide"}, "")
			if err != nil {
				t.Fatal(err)
			}
			cookie := loginCookie(t, srv.URL, tok.Token)
			if code := cookieStatus(t, srv.URL+"/api/auth/me", cookie); code != http.StatusOK {
				t.Fatalf("tenant session /api/auth/me -> %d", code)
			}
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/actors", nil)
			req.AddCookie(cookie)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("tenant session actors -> %d", resp.StatusCode)
			}
			var actors []map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&actors); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, actor := range actors {
				if actor["id"] == "owner-1" {
					t.Fatalf("tenant session saw default owner: %#v", actors)
				}
				if actor["id"] == "owner-a" {
					found = true
				}
			}
			if !found {
				t.Fatalf("tenant session missing owner-a: %#v", actors)
			}
		})
	}
}

func TestMetricsRefusesLowPrivilegeToken(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, owner := startAPIOn(t, item.dsn)
			if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
				t.Fatal(err)
			}
			issued, err := f.IssueNamedToken("", "clerk-1", "decide-only", []string{"decide"}, "")
			if err != nil {
				t.Fatal(err)
			}
			if code := bearerGetStatus(t, srv.URL+"/metrics", issued.Token); code != http.StatusForbidden {
				t.Fatalf("decide token GET /metrics -> %d, want 403", code)
			}
			if code := bearerGetStatus(t, srv.URL+"/metrics", owner); code != http.StatusOK {
				t.Fatalf("owner GET /metrics -> %d", code)
			}
		})
	}
}

func TestWebhookUsesTriggerTenant(t *testing.T) {
	for _, item := range apiSecurityBackends(t) {
		t.Run(item.name, func(t *testing.T) {
			f, srv, _ := startAPIOn(t, item.dsn)
			tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
			if err := tenant.RegisterPerson(model.Person{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner", "policy", "decide", "act"}}); err != nil {
				t.Fatal(err)
			}
			d, _, err := tenant.Define(engine.DefineInput{
				Goal:           "Decide whether a synthetic parcel record is complete",
				Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
				People:         []model.Person{{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner", "policy", "decide", "act"}}},
				AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
				CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tenant.UpsertTrigger("owner-a", model.InboundTrigger{
				ID: "hook-a", DomainID: d.ID, Kind: "webhook", Enabled: true, Secret: "tenant-secret", ItemID: "parcel-a",
			}); err != nil {
				t.Fatal(err)
			}
			body := []byte(`{"item_id":"parcel-a"}`)
			ts := "1767225600"
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/domains/"+d.ID+"/triggers/webhook/hook-a", bytes.NewReader(body))
			req.Header.Set(auth.SignatureHeader, auth.SignWebhook("tenant-secret", ts, body))
			req.Header.Set(auth.TimestampHeader, ts)
			req.Header.Set("Idempotency-Key", "tenant-hook")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode >= 300 {
				t.Fatalf("tenant webhook -> %d %s", resp.StatusCode, raw)
			}
		})
	}
}

type namedDSN struct {
	name string
	dsn  string
}

func apiSecurityBackends(t *testing.T) []namedDSN {
	t.Helper()
	out := []namedDSN{{name: "sqlite", dsn: filepath.Join(t.TempDir(), "api-security.db")}}
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		out = append(out, namedDSN{name: "postgres", dsn: dsn})
	}
	return out
}

func startAPIOn(t *testing.T, dsn string) (*engine.Factory, *httptest.Server, string) {
	t.Helper()
	f, err := engine.Open(dsn, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" {
		token, err = f.IssueToken("owner-1")
		if err != nil {
			t.Fatal(err)
		}
	}
	apiSrv := api.New(f, nil)
	apiSrv.AllowedRoot = os.TempDir()
	srv := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(srv.Close)
	return f, srv, token
}

func ownerID(token string, f *engine.Factory) string {
	person, err := f.AuthenticateToken(token)
	if err != nil {
		return "owner-1"
	}
	return person.ID
}

func loginCookie(t *testing.T, base, token string) *http.Cookie {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/api/auth/login", bytes.NewReader(mustJSON(t, map[string]any{"token": token})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("login -> %d %s", resp.StatusCode, body)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.CookieName {
			return cookie
		}
	}
	t.Fatal("login did not set a session cookie")
	return nil
}

func cookieStatus(t *testing.T, url string, cookie *http.Cookie) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func bearerGetStatus(t *testing.T, url, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
