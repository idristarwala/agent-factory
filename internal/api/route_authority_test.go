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
var ownerPolicyAuthorityExceptions = map[string]string{
	"GET /api/tokens":                            "callers may list their own tokens",
	"POST /api/tokens":                           "callers may issue a token for themselves",
	"DELETE /api/tokens/{id}":                    "callers may revoke their own token",
	"POST /api/tokens/{id}":                      "callers may revoke their own token",
	"GET /api/sessions":                          "callers may list their own sessions",
	"DELETE /api/sessions/{id}":                  "callers may end their own session",
	"POST /api/sessions/{id}":                    "callers may end their own session",
	"POST /api/standing-permissions":             "handler checks the domain decide grant",
	"POST /api/standing-permissions/{id}/extend": "handler checks the domain decide grant",
	"POST /api/pins":                             "handler checks the domain decide grant",
	"DELETE /api/pins/{id}":                      "handler checks the domain decide grant",
	"POST /api/pins/{id}/release":                "handler checks the domain decide grant",
	"POST /api/domains/{id}/pins":                "handler checks the domain decide grant",
	"DELETE /api/domains/{id}/pins/{pin}":        "handler checks the domain decide grant",
	"POST /api/approvals/bulk-preview":           "handler checks the domain decide grant",
	"POST /api/lessons/confirm-understanding":    "handler checks the lesson speaker authority",
	"POST /api/feedback/confirm":                 "handler checks the lesson speaker authority",
	"POST /api/lessons/pause":                    "handler checks the domain decide grant",
	"POST /api/lessons/withdraw":                 "handler checks the domain decide grant",
	"POST /api/lessons/activate":                 "handler checks the domain decide grant",
	"POST /api/lessons/classify":                 "handler checks the domain policy grant",
	"POST /api/patterns/{id}/review":             "handler checks the domain decide or policy grant",
	"POST /api/cases/{id}/board":                 "handler checks the domain decide grant",
}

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
		if _, documented := ownerPolicyAuthorityExceptions[desc.Method+" "+desc.Path]; documented {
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

func TestClerkManagesOwnTokensAndSessions(t *testing.T) {
	f, srv, owner := startAPI(t, "self-service-identity.db")
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "clerk-2", Name: "Other", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerk, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	own, err := f.IssueNamedToken("clerk-1", "clerk-1", "clerk-own", []string{"decide"}, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.IssueNamedToken("owner-1", "clerk-2", "other-own", []string{"decide"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = owner

	if code := bearerStatus(t, clerk, http.MethodGet, srv.URL+"/api/tokens"); code != http.StatusOK {
		t.Fatalf("clerk GET own tokens -> %d, want 200", code)
	}
	if code := bearerStatus(t, clerk, http.MethodGet, srv.URL+"/api/sessions"); code != http.StatusOK {
		t.Fatalf("clerk GET own sessions -> %d, want 200", code)
	}
	if code := bearerStatus(t, clerk, http.MethodGet, srv.URL+"/api/actors"); code != http.StatusForbidden {
		t.Fatalf("clerk GET /api/actors -> %d, want 403", code)
	}
	if code := bearerStatus(t, clerk, http.MethodGet, srv.URL+"/api/tokens?actor_id=clerk-2"); !refused(code) {
		t.Fatalf("clerk list another actor's tokens -> %d, want a refusal", code)
	}
	if code := bearerStatus(t, clerk, http.MethodDelete, srv.URL+"/api/tokens/"+other.ID); !refused(code) {
		t.Fatalf("clerk revoke another actor's token -> %d, want a refusal", code)
	}
	if code := bearerStatus(t, clerk, http.MethodDelete, srv.URL+"/api/tokens/"+own.ID); code != http.StatusOK {
		t.Fatalf("clerk revoke own token -> %d, want 200", code)
	}
}

func TestDomainExpertKeepsReviewAuthority(t *testing.T) {
	f, srv, owner := startAPI(t, "domain-expert-rbac.db")
	dir := writeDomain(t)
	_ = post(t, owner, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	if err := f.RegisterPerson(model.Person{ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	expert, err := f.IssueToken("expert-1")
	if err != nil {
		t.Fatal(err)
	}
	clerk, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}

	grant := map[string]any{
		"domain_id": "catalog-cleanup", "case_kind": "cluster", "action": "decide",
		"configuration_min": 1, "configuration_max": 10, "error_limit": 0.2, "ends_at": "2027-01-01T00:00:00Z",
	}
	if code, body := postStatus(t, clerk, srv.URL+"/api/standing-permissions", grant); !refused(code) {
		t.Fatalf("clerk grant standing -> %d %#v, want a refusal", code, body)
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/standing-permissions", grant); code != http.StatusOK {
		t.Fatalf("expert grant standing -> %d %#v, want 200", code, body)
	}

	pin := map[string]any{"domain_id": "catalog-cleanup", "subject_id": "cluster-1", "value": "normalize", "reason": "keep"}
	if code, body := postStatus(t, clerk, srv.URL+"/api/pins", pin); !refused(code) {
		t.Fatalf("clerk pin -> %d %#v, want a refusal", code, body)
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/pins", pin); code == http.StatusForbidden {
		t.Fatalf("expert pin -> %d %#v, want the handler to run", code, body)
	}
	if code, body := postStatus(t, clerk, srv.URL+"/api/domains/catalog-cleanup/pins", pin); !refused(code) {
		t.Fatalf("clerk domain pin -> %d %#v, want a refusal", code, body)
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/domains/catalog-cleanup/pins", pin); code == http.StatusForbidden {
		t.Fatalf("expert domain pin -> %d %#v, want the handler to run", code, body)
	}
	if code, body := postStatus(t, clerk, srv.URL+"/api/approvals/bulk-preview", map[string]any{"proposal_ids": []string{"missing"}}); !refused(code) {
		t.Fatalf("clerk bulk preview -> %d %#v, want a refusal", code, body)
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/approvals/bulk-preview", map[string]any{"proposal_ids": []string{"missing"}}); code == http.StatusForbidden {
		t.Fatalf("expert bulk preview -> %d %#v, want the handler to run", code, body)
	}
}

func refused(code int) bool {
	return code == http.StatusForbidden || code == http.StatusBadRequest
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
