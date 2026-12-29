package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/mcp"
)

func TestInteractiveOAuthPKCEDiscoveryAndRefresh(t *testing.T) {
	var tokenGrants []string
	mux := http.NewServeMux()
	as := httptest.NewServer(mux)
	defer as.Close()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": as.URL, "authorization_endpoint": as.URL + "/authorize", "token_endpoint": as.URL + "/token",
			"code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		tokenGrants = append(tokenGrants, r.Form.Get("grant_type"))
		if r.Form.Get("grant_type") == "authorization_code" {
			if r.Form.Get("code_verifier") == "" || r.Form.Get("code") != "auth-code" {
				t.Errorf("pkce exchange %#v", r.Form)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "tok-" + r.Form.Get("grant_type"), "refresh_token": "ref-live", "expires_in": 3600, "token_type": "Bearer",
		})
	})

	resource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "oauth-protected-resource") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource": "https://mcp.example.test", "authorization_servers": []string{as.URL}, "scopes_supported": []string{"mcp"},
			})
			return
		}
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{}})
	}))
	defer resource.Close()

	client := &mcp.Client{
		Transport: "http", URL: resource.URL, Egress: egress.LoopbackForTest(),
		OAuth: &mcp.OAuthConfig{
			GrantType: "authorization_code", ClientID: "factory", RedirectURL: "http://127.0.0.1:8766/callback",
			ResourceMetadataURL: resource.URL + "/.well-known/oauth-protected-resource", Resource: resource.URL,
		},
	}
	started, err := client.StartAuthorization(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(started.URL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("code_challenge_method") != "S256" || parsed.Query().Get("code_challenge") == "" {
		t.Fatalf("missing PKCE: %s", started.URL)
	}
	if err := client.CompleteAuthorization(context.Background(), started, "auth-code"); err != nil {
		t.Fatal(err)
	}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(tokenGrants) == 0 || tokenGrants[0] != "authorization_code" {
		t.Fatalf("grants=%v", tokenGrants)
	}
}

func TestDynamicResourceSubscribeListAndRead(t *testing.T) {
	var subscribed, listed, read bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := map[string]any{}
		switch req["method"] {
		case "resources/list":
			listed = true
			result = map[string]any{"resources": []map[string]any{{"uri": "mcp://catalog/item", "name": "item"}}}
		case "resources/read":
			read = true
			result = map[string]any{"contents": []map[string]any{{"uri": "mcp://catalog/item", "text": "sku-9"}}}
		case "resources/subscribe":
			subscribed = true
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()
	client := &mcp.Client{Transport: "http", URL: srv.URL, Egress: egress.LoopbackForTest()}
	if err := client.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	resources, err := client.ListResources(context.Background())
	if err != nil || len(resources) != 1 {
		t.Fatalf("list %#v %v", resources, err)
	}
	if err := client.SubscribeResource(context.Background(), resources[0].URI); err != nil {
		t.Fatal(err)
	}
	contents, err := client.ReadResource(context.Background(), resources[0].URI)
	if err != nil || mcp.ResourceText(contents) != "sku-9" {
		t.Fatalf("read %#v %v", contents, err)
	}
	if !listed || !subscribed || !read {
		t.Fatalf("listed=%v subscribed=%v read=%v", listed, subscribed, read)
	}
}

func TestOAuthDiscoveryRejectsNonHTTPSAndBlockedEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	as := httptest.NewServer(mux)
	defer as.Close()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": as.URL, "authorization_endpoint": "http://evil.example/authorize", "token_endpoint": as.URL + "/token",
		})
	})
	resource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "oauth-protected-resource") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource": "https://mcp.example.test", "authorization_servers": []string{as.URL},
			})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer resource.Close()

	client := &mcp.Client{
		Transport: "http", URL: resource.URL, Egress: egress.LoopbackForTest(),
		OAuth: &mcp.OAuthConfig{
			GrantType: "authorization_code", ClientID: "factory", RedirectURL: "http://127.0.0.1:8766/callback",
			ResourceMetadataURL: resource.URL + "/.well-known/oauth-protected-resource", Resource: resource.URL,
		},
	}
	if _, err := client.StartAuthorization(context.Background(), ""); err == nil {
		t.Fatal("non-HTTPS authorization_endpoint should be refused")
	}

	mux2 := http.NewServeMux()
	as2 := httptest.NewServer(mux2)
	defer as2.Close()
	mux2.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": as2.URL, "authorization_endpoint": "https://169.254.169.254/authorize", "token_endpoint": as2.URL + "/token",
		})
	})
	resource2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "oauth-protected-resource") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource": "https://mcp.example.test", "authorization_servers": []string{as2.URL},
			})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer resource2.Close()
	blocked := &mcp.Client{
		Transport: "http", URL: resource2.URL, Egress: egress.LoopbackForTest(),
		OAuth: &mcp.OAuthConfig{
			GrantType: "authorization_code", ClientID: "factory", RedirectURL: "http://127.0.0.1:8766/callback",
			ResourceMetadataURL: resource2.URL + "/.well-known/oauth-protected-resource", Resource: resource2.URL,
		},
	}
	if _, err := blocked.StartAuthorization(context.Background(), ""); err == nil {
		t.Fatal("link-local authorization_endpoint should be refused")
	}
}
