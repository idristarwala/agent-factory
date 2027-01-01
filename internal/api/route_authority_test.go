package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/model"
)

// Documented exceptions for owner- or policy-scoped routes that may keep an
// empty MinAuthority. Keep this empty unless a route is intentionally open.
var ownerPolicyAuthorityExceptions = map[string]string{}

func TestOwnerAndPolicyRoutesDeclareMinAuthority(t *testing.T) {
	for _, desc := range api.RouteDescriptors() {
		if !ownerOrPolicyScoped(desc) {
			continue
		}
		key := desc.Method + " " + desc.Path
		if desc.MinAuthority == "owner" || desc.MinAuthority == "owner_or_policy" {
			continue
		}
		if reason, ok := ownerPolicyAuthorityExceptions[key]; ok && strings.TrimSpace(reason) != "" {
			continue
		}
		t.Errorf("%s has empty MinAuthority and no documented exception", key)
	}
}

func TestClerkSessionAndUnscopedTokenRefuseOwnerAndPolicyRoutes(t *testing.T) {
	f, srv, _ := startAPI(t, "owner-policy-rbac.db")
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerkToken, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	sessionClient := clerkSessionClient(t, srv, clerkToken)

	for _, desc := range api.RouteDescriptors() {
		if desc.Public || desc.Webhook || desc.Method == http.MethodHead {
			continue
		}
		if !clerkMustRefuse(desc) {
			continue
		}
		path := instantiateRoute(desc.Path)
		if code := bearerStatus(t, clerkToken, desc.Method, srv.URL+path); code != http.StatusForbidden {
			t.Errorf("unscoped clerk token %s %s -> %d, want 403", desc.Method, desc.Path, code)
		}
		if code := sessionStatus(t, sessionClient, desc.Method, srv.URL+path); code != http.StatusForbidden {
			t.Errorf("clerk session %s %s -> %d, want 403", desc.Method, desc.Path, code)
		}
	}
}

func TestAddonRemoveAndShadowPostRequireAuthority(t *testing.T) {
	f, srv, owner := startAPI(t, "method-authority.db")
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerk, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := f.IssueNamedToken("owner-1", "clerk-1", "clerk-decide", []string{"decide"}, "")
	if err != nil {
		t.Fatal(err)
	}

	for _, caller := range []string{clerk, scoped.Token} {
		if code := bearerStatus(t, caller, http.MethodDelete, srv.URL+"/api/addons/sample-addon/remove"); code != http.StatusForbidden {
			t.Fatalf("DELETE /api/addons/{name}/remove -> %d, want 403", code)
		}
		if code := bearerStatus(t, caller, http.MethodPost, srv.URL+"/api/shadow/sample-id"); code != http.StatusForbidden {
			t.Fatalf("POST /api/shadow/{id} -> %d, want 403", code)
		}
	}

	if code := bearerStatus(t, owner, http.MethodDelete, srv.URL+"/api/addons/sample-addon/remove"); code == http.StatusForbidden || code == http.StatusMethodNotAllowed {
		t.Fatalf("owner DELETE remove -> %d, want the handler to run", code)
	}
	if code := bearerStatus(t, owner, http.MethodPost, srv.URL+"/api/shadow/sample-id"); code == http.StatusForbidden || code == http.StatusMethodNotAllowed {
		t.Fatalf("owner POST /api/shadow/{id} -> %d, want the handler to run", code)
	}
}

func TestRegisteredPathUnregisteredMethodReturns405(t *testing.T) {
	_, srv, token := startAPI(t, "unregistered-method.db")
	if code := bearerStatus(t, token, http.MethodPut, srv.URL+"/api/actors"); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT /api/actors -> %d, want 405", code)
	}
	if code := bearerStatus(t, token, http.MethodDelete, srv.URL+"/api/shadow/sample-id"); code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/shadow/{id} -> %d, want 405", code)
	}
}

func ownerOrPolicyScoped(desc api.RouteDescriptor) bool {
	return desc.ReadScope == "owner" || desc.ReadScope == "policy" || desc.WriteScope == "owner" || desc.WriteScope == "policy"
}

func clerkMustRefuse(desc api.RouteDescriptor) bool {
	return desc.ReadScope == "owner" || desc.ReadScope == "policy" || desc.WriteScope == "owner" || desc.WriteScope == "policy"
}

func clerkSessionClient(t *testing.T, srv *httptest.Server, token string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]any{"token": token})
	resp, err := client.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("clerk login -> %d %s", resp.StatusCode, raw)
	}
	return client
}

func bearerStatus(t *testing.T, token, method, url string) int {
	t.Helper()
	var body io.Reader
	if method != http.MethodGet && method != http.MethodHead {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func sessionStatus(t *testing.T, client *http.Client, method, url string) int {
	t.Helper()
	var body io.Reader
	if method != http.MethodGet && method != http.MethodHead {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
