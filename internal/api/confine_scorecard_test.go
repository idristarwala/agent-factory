package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"net/http/httptest"
)

func startConfinedAPI(t *testing.T, root string) (*engine.Factory, *httptest.Server, string) {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "confine.db"), providers.NewOffline(), clock.NewFrozen())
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
	return f, srv, token
}

func TestScorecardAndSubmissionWritesAreConfined(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	f, srv, owner := startConfinedAPI(t, root)
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerk, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}

	code, _ := postStatus(t, clerk, srv.URL+"/api/proveit/scorecard", map[string]any{
		"recorded": map[string]any{}, "version": "1.3.3", "out_dir": filepath.Join(root, "card"),
	})
	if code != http.StatusForbidden {
		t.Fatalf("clerk scorecard write -> %d, want 403", code)
	}
	code, _ = postStatus(t, clerk, srv.URL+"/api/benchmarks/submissions", map[string]any{
		"benchmark": "tsb-ad", "dataset": "tsb-ad", "synthetic": true, "out_dir": filepath.Join(root, "sub"),
	})
	if code != http.StatusForbidden {
		t.Fatalf("clerk submission write -> %d, want 403", code)
	}

	escape := filepath.Join(outside, "escaped-card")
	code, _ = postStatus(t, owner, srv.URL+"/api/proveit/scorecard", map[string]any{
		"recorded": map[string]any{}, "version": "1.3.3", "out_dir": escape,
	})
	if code != http.StatusForbidden {
		t.Fatalf("escaped scorecard out_dir -> %d, want 403", code)
	}
	if _, err := os.Stat(escape); err == nil {
		t.Fatal("escaped scorecard out_dir created files")
	}

	escapeSub := filepath.Join(outside, "escaped-sub")
	code, _ = postStatus(t, owner, srv.URL+"/api/benchmarks/submissions", map[string]any{
		"benchmark": "tsb-ad", "dataset": "tsb-ad", "synthetic": true, "out_dir": escapeSub,
	})
	if code != http.StatusForbidden {
		t.Fatalf("escaped submission out_dir -> %d, want 403", code)
	}
	if _, err := os.Stat(escapeSub); err == nil {
		t.Fatal("escaped submission out_dir created files")
	}

	_, emptySrv, emptyOwner := startConfinedAPI(t, "")
	code, _ = postStatus(t, emptyOwner, emptySrv.URL+"/api/proveit/scorecard", map[string]any{
		"recorded": map[string]any{}, "version": "1.3.3", "out_dir": filepath.Join(root, "no-root"),
	})
	if code != http.StatusForbidden {
		t.Fatalf("empty AllowedRoot scorecard write -> %d, want 403", code)
	}

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/proveit/scorecard/..\\..\\etc", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+owner)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("backslash scorecard version -> %d, want 400/403", resp.StatusCode)
	}
}
