package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestMCPOAuthCallbackRequiresLaxStateCookie(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	mux := http.NewServeMux()
	as := httptest.NewServer(mux)
	defer as.Close()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": as.URL, "authorization_endpoint": as.URL + "/authorize", "token_endpoint": as.URL + "/token",
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "refresh_token": "ref", "expires_in": 3600, "token_type": "Bearer"})
	})
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		switch req["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "oauth-mcp"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer mcpSrv.Close()

	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1,localhost")
	f, srv, token := startAPI(t, "mcp-oauth.db")
	f.EgressAllowlist = []string{"127.0.0.1", "localhost"}
	_, _, err := f.Define(engine.DefineInput{
		DomainID: "oauth-mcp", Goal: "oauth", CaseDefinition: "item", Skill: "x",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		MCP: []domains.MCPServer{{
			Name: "remote", Transport: "http", URL: mcpSrv.URL,
			OAuth: &domains.MCPOAuth{
				GrantType: "authorization_code", ClientID: "factory",
				AuthorizationURL: as.URL + "/authorize", TokenURL: as.URL + "/token",
				RedirectURL: srv.URL + "/api/mcp/oauth/callback",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{
		"domain_id": "oauth-mcp", "server": "remote", "redirect_url": srv.URL + "/api/mcp/oauth/callback",
	})
	startReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/mcp/oauth/start", bytes.NewReader(raw))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Authorization", "Bearer "+token)
	startResp, err := http.DefaultClient.Do(startReq)
	if err != nil {
		t.Fatal(err)
	}
	defer startResp.Body.Close()
	var started map[string]any
	_ = json.NewDecoder(startResp.Body).Decode(&started)
	if startResp.StatusCode != 200 {
		t.Fatalf("start status=%d body=%v", startResp.StatusCode, started)
	}
	state, _ := started["state"].(string)
	if state == "" {
		t.Fatalf("missing state %#v", started)
	}
	var stateCookie *http.Cookie
	for _, c := range startResp.Cookies() {
		if c.Name == "agent_factory_mcp_oauth_state" && c.Value != "" {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing MCP OAuth state cookie")
	}
	if stateCookie.SameSite != http.SameSiteLaxMode || !stateCookie.HttpOnly {
		t.Fatalf("cookie=%#v", stateCookie)
	}

	missing, err := http.Get(srv.URL + "/api/mcp/oauth/callback?code=auth-code&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	_ = missing.Body.Close()
	if missing.StatusCode == 200 {
		t.Fatal("callback without state cookie should fail")
	}

	mismatch, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/mcp/oauth/callback?code=auth-code&state="+url.QueryEscape(state), nil)
	mismatch.AddCookie(&http.Cookie{Name: "agent_factory_mcp_oauth_state", Value: "other"})
	mismatchResp, err := http.DefaultClient.Do(mismatch)
	if err != nil {
		t.Fatal(err)
	}
	_ = mismatchResp.Body.Close()
	if mismatchResp.StatusCode == 200 {
		t.Fatal("mismatched state cookie should fail")
	}

	okReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/mcp/oauth/callback?code=auth-code&state="+url.QueryEscape(state), nil)
	okReq.AddCookie(stateCookie)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	defer okResp.Body.Close()
	if okResp.StatusCode != 200 {
		t.Fatalf("callback status=%d", okResp.StatusCode)
	}
}
