package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/openapi"
)

func TestOpenAPICoversEveryRegisteredRoute(t *testing.T) {
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(openapi.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("openapi %s", spec.OpenAPI)
	}
	routes := api.HTTPRoutes()
	if len(routes) < 90 {
		t.Fatalf("expected full route catalog, got %d", len(routes))
	}
	for _, route := range routes {
		methods, ok := spec.Paths[route.Path]
		if !ok {
			t.Errorf("OpenAPI missing path %s", route.Path)
			continue
		}
		if _, ok := methods[strings.ToLower(route.Method)]; !ok {
			t.Errorf("OpenAPI missing %s %s", route.Method, route.Path)
		}
	}

	_, srv, token := startAPI(t, "openapi-coverage.db")
	for _, route := range routes {
		path := instantiateRoute(route.Path)
		req, err := http.NewRequest(route.Method, srv.URL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound && strings.Contains(string(body), "404 page not found") {
			t.Errorf("mux has no handler for %s %s", route.Method, route.Path)
		}
	}
}

func TestHTTPRoutesCoverMuxRegistrations(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("server.go"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)"`)
	catalog := map[string]bool{}
	for _, route := range api.HTTPRoutes() {
		catalog[route.Path] = true
		catalog[route.Method+" "+route.Path] = true
	}
	for _, match := range re.FindAllStringSubmatch(string(raw), -1) {
		pattern := match[1]
		method, path, found := strings.Cut(pattern, " ")
		if !found {
			path = pattern
			method = ""
		}
		if path == "/" {
			continue
		}
		if strings.HasSuffix(path, "/") {
			prefix := strings.TrimSuffix(path, "/")
			covered := false
			for _, route := range api.HTTPRoutes() {
				if route.Path == prefix || strings.HasPrefix(route.Path, prefix+"/") {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("prefix handler %s is not represented in HTTPRoutes", path)
			}
			continue
		}
		if !catalog[path] {
			t.Errorf("mux path %s is missing from HTTPRoutes", path)
		}
		if method != "" && !catalog[method+" "+path] && path != "/api/openapi.json" {
			// Exact method+path pairs that the mux registers directly must appear.
			foundMethod := false
			for _, route := range api.HTTPRoutes() {
				if route.Path == path && route.Method == method {
					foundMethod = true
					break
				}
			}
			if !foundMethod {
				t.Errorf("mux route %s %s is missing from HTTPRoutes", method, path)
			}
		}
	}
}

func instantiateRoute(path string) string {
	replacer := strings.NewReplacer(
		"{id}", "sample-id",
		"{pin}", "sample-pin",
		"{name}", "sample-addon",
		"{trigger_id}", "sample-trigger",
	)
	return replacer.Replace(path)
}

func TestOpenAPIServedFromLiveHandler(t *testing.T) {
	_, srv, _ := startAPI(t, "openapi-live.db")
	resp, err := http.Get(srv.URL + "/api/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var spec map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&spec); err != nil {
		t.Fatal(err)
	}
	paths, _ := spec["paths"].(map[string]any)
	if len(paths) < 90 {
		t.Fatalf("live OpenAPI has %d paths", len(paths))
	}
}
