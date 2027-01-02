package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathConfinementMatchesKeysLikeHandlers(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, "pack"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{AllowedRoot: root}
	confined := func(path, body string) (*http.Request, error) {
		t.Helper()
		desc, ok := LookupRoute(http.MethodPost, path)
		if !ok {
			t.Fatalf("no route %s", path)
		}
		return s.confineDeclaredPaths(httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)), desc)
	}
	for _, body := range []string{
		`{"path":"/etc"}`,
		`{"Path":"/etc"}`,
		`{"PATH":"../.."}`,
		`{"path":"pack","Path":"/etc"}`,
		`{"Path":"/etc","path":"pack"}`,
		`{"path":"/etc","path":null}`,
		`{"path":"/etc","path":"pack"}`,
	} {
		if _, err := confined("/api/domains/load", body); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
	// encoding/json also matches the long s, so the check has to.
	if _, err := confined("/api/evaluations", `{"caſes_path":"/etc"}`); err == nil {
		t.Error("a folded key was accepted")
	}

	r, err := confined("/api/domains/load", `{"Path":"pack","other":{"path":"/left/alone"},"big":9007199254740993}`)
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Path  string            `json:"path"`
		Other map[string]string `json:"other"`
		Big   json.Number       `json:"big"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		t.Fatal(err)
	}
	if in.Path != resolved || in.Other["path"] != "/left/alone" || in.Big != "9007199254740993" {
		t.Fatalf("handler would read %#v, want path %s", in, resolved)
	}
}
