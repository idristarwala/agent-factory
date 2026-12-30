package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
)

func TestRouteDescriptorsCoverEveryCatalogRoute(t *testing.T) {
	routes := api.HTTPRoutes()
	descs := api.RouteDescriptors()
	if len(descs) != len(routes) {
		t.Fatalf("descriptors %d catalog %d", len(descs), len(routes))
	}
	index := map[string]api.RouteDescriptor{}
	for _, item := range descs {
		index[item.Method+" "+item.Path] = item
		if item.Method == "" || item.Path == "" {
			t.Fatalf("empty descriptor %#v", item)
		}
	}
	for _, route := range routes {
		if _, ok := index[route.Method+" "+route.Path]; !ok {
			t.Errorf("missing descriptor for %s %s", route.Method, route.Path)
		}
	}
}

func TestUnmappedAPIRouteFailsClosed(t *testing.T) {
	_, srv, token := startAPI(t, "unmapped-route.db")
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/this-route-is-not-declared", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unmapped route -> %d %s, want 403", resp.StatusCode, body)
	}
}

func TestDeclaredPathConfinementMiddleware(t *testing.T) {
	f, _, token := startAPI(t, "confine-middleware.db")
	root := t.TempDir()
	outside := t.TempDir()
	apiSrv := api.New(f, nil)
	apiSrv.AllowedRoot = root
	handler := apiSrv.Handler()

	body, _ := json.Marshal(map[string]any{"path": filepath.Join(outside, "secret")})
	req := httptest.NewRequest(http.MethodPost, "/api/domains/load", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusBadRequest {
		t.Fatalf("escaped path -> %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/proveit/scorecard/../etc", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("unsafe scorecard segment succeeded: %s", rec.Body.String())
	}
}

func TestRouteRateLimitBuckets(t *testing.T) {
	login, ok := api.LookupRoute(http.MethodPost, "/api/auth/login")
	if !ok || login.RateLimitBucket != "login" {
		t.Fatalf("login bucket %#v", login)
	}
	propose, ok := api.LookupRoute(http.MethodPost, "/api/propose")
	if !ok || propose.RateLimitBucket != "llm" {
		t.Fatalf("propose bucket %#v", propose)
	}
	webhook, ok := api.LookupRoute(http.MethodPost, "/api/domains/demo/triggers/webhook/t1")
	if !ok || webhook.RateLimitBucket != "webhook" || !webhook.Webhook {
		t.Fatalf("webhook %#v", webhook)
	}
}

func TestFilesystemRoutesDeclareConfinedFields(t *testing.T) {
	need := map[string]string{
		"POST /api/domains/load":               "path",
		"POST /api/addons":                     "path",
		"POST /api/evaluations":                "cases_path",
		"POST /api/proveit/scorecard":          "out_dir",
		"POST /api/benchmarks/submissions":     "out_dir",
		"POST /api/challenges/packs":           "path",
		"GET /api/proveit/scorecard/{version}": "version",
	}
	for _, desc := range api.RouteDescriptors() {
		key := desc.Method + " " + desc.Path
		want, ok := need[key]
		if !ok {
			continue
		}
		found := false
		for _, field := range desc.ConfinedPathFields {
			if field.Name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing ConfinedPathFields %s", key, want)
		}
		delete(need, key)
	}
	if len(need) != 0 {
		t.Fatalf("missing routes %#v", need)
	}
}
