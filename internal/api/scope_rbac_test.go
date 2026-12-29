package api_test

import (
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestFindingsScopedTokenCannotReadSensitiveRoutes(t *testing.T) {
	f, srv, owner := startAPI(t, "scopes.db")
	if err := f.RegisterPerson(model.Person{ID: "finder-1", Name: "Finder", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	scoped, err := f.IssueNamedToken("owner-1", "finder-1", "findings-only", []string{"findings"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = owner
	for _, path := range []string{"/api/cases", "/api/actors", "/api/tokens", "/api/sessions", "/api/domains/missing/holdout-split"} {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+scoped.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET %s with findings scope -> %d, want 403", path, resp.StatusCode)
		}
	}
	code, _ := postStatus(t, scoped.Token, srv.URL+"/api/admit", map[string]any{"domain_id": "x", "item_id": "y"})
	if code != http.StatusForbidden {
		t.Fatalf("unmapped POST /api/admit with findings scope -> %d, want 403", code)
	}
}

func TestClerkCannotCallPrivilegedMutations(t *testing.T) {
	f, srv, _ := startAPI(t, "clerk-rbac.db")
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerk, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/investigations",
		"/api/proveit/release-gate",
		"/api/proveit/fdr-gate",
		"/api/lessons/reassess",
		"/api/generality",
		"/api/learning-curves",
	} {
		code, body := postStatus(t, clerk, srv.URL+path, map[string]any{})
		if code != http.StatusForbidden {
			t.Fatalf("clerk POST %s -> %d %#v, want 403", path, code, body)
		}
	}
}
