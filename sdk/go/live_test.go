package agentfactory

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
	"net/http/httptest"
)

func TestLiveSDKAgainstHTTPTestServer(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "sdk-live.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	client := New(srv.URL, token)
	if _, err := client.Health(); err != nil {
		t.Fatal(err)
	}
	spec, err := client.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	paths, _ := spec["paths"].(map[string]any)
	if len(paths) < 90 {
		t.Fatalf("openapi paths %d", len(paths))
	}
	if _, err := client.Status(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Me(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.OIDCStatus(); err != nil {
		t.Fatal(err)
	}
	actor, err := client.UpsertActor(map[string]any{"id": "clerk-1", "name": "Clerk", "authorities": []string{"decide"}})
	if err != nil || actor["id"] != "clerk-1" {
		t.Fatalf("actor %#v %v", actor, err)
	}
	if _, err := client.ListActors(); err != nil {
		t.Fatal(err)
	}
	issued, err := client.IssueToken(map[string]any{"actor_id": "clerk-1", "name": "sdk", "scopes": []string{"decide"}})
	if err != nil || issued["token"] == "" {
		t.Fatalf("token %#v %v", issued, err)
	}
	if _, err := client.ListTokens(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListSessions(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListStandingPermissions(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListOverrides(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListCheckDrafts(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListDeferred(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ReadStream("missing-case", "-1"); err != nil {
		// Missing streams still return a Durable Streams payload or a JSON error from a live handler.
		t.Log(err)
	}
}
