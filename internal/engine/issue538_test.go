package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestMCPOAuthPendingExpiresAndCaps(t *testing.T) {
	frozen := clock.NewFrozen()
	f, err := Open(filepath.Join(t.TempDir(), "oauth-pending.db"), providers.NewOffline(), frozen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.oauthMu.Lock()
	f.oauthPending = map[string]mcpOAuthPending{}
	for i := 0; i < oauthPendingMax+4; i++ {
		state := string(rune('a' + i))
		f.oauthPending[state] = mcpOAuthPending{DomainID: "d", Server: "s", CreatedAt: frozen.Now()}
	}
	f.pruneOAuthPendingLocked()
	if len(f.oauthPending) > oauthPendingMax {
		f.oauthMu.Unlock()
		t.Fatalf("pending=%d", len(f.oauthPending))
	}
	f.oauthPending["stale"] = mcpOAuthPending{DomainID: "d", Server: "s", CreatedAt: frozen.Now().Add(-oauthPendingTTL - time.Second)}
	f.oauthMu.Unlock()
	if _, err := f.FinishMCPOAuth("stale", "code"); err == nil {
		t.Fatal("expired OAuth state should be refused")
	}
}

func TestMCPResourceRefreshGatesAndAllowlistsURI(t *testing.T) {
	var lists, reads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"resources": map[string]any{}}, "serverInfo": map[string]any{"name": "catalog"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{}}
		case "resources/list":
			lists++
			result = map[string]any{"resources": []map[string]any{{"uri": "mcp://catalog/item", "name": "item"}}}
		case "resources/subscribe":
			result = map[string]any{}
		case "resources/read":
			reads++
			params, _ := req["params"].(map[string]any)
			if params["uri"] != "mcp://catalog/item" {
				t.Errorf("unexpected uri %v", params["uri"])
			}
			result = map[string]any{"contents": []map[string]any{{"uri": "mcp://catalog/item", "text": "sku-9"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer srv.Close()

	f, err := Open(filepath.Join(t.TempDir(), "mcp-res.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.EgressAllowlist = []string{"127.0.0.1", "localhost"}
	d, _, err := f.Define(DefineInput{
		DomainID: "mcp-res", Goal: "read catalog", CaseDefinition: "item",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:       "x",
		MCP:         []domains.MCPServer{{Name: "catalog", Transport: "http", URL: srv.URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.mcpResourceTools(d)
	firstLists := lists
	_ = f.mcpResourceTools(d)
	if lists != firstLists {
		t.Fatalf("refresh listed resources again without ResourcesChanged: %d -> %d", firstLists, lists)
	}
	if _, _, err := f.handleMCPResourceTool(context.Background(), d, toolReadMCPResource, map[string]any{"uri": "mcp://secret/other"}); err == nil {
		t.Fatal("unadvertised URI should be refused")
	}
	got, handled, err := f.handleMCPResourceTool(context.Background(), d, toolReadMCPResource, map[string]any{"uri": "mcp://catalog/item"})
	if err != nil || !handled || got != "sku-9" {
		t.Fatalf("advertised read %#v handled=%v err=%v", got, handled, err)
	}
	if reads != 1 {
		t.Fatalf("reads=%d", reads)
	}
}

func TestPinDeclaredAddonsRequiresReviewAndRefreshesChecks(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "declared-addon.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}
	if err := f.RegisterPerson(owner); err != nil {
		t.Fatal(err)
	}
	addon, err := f.InstallAddon(owner.ID, model.AddonPackage{
		Name: "price-checks", Version: "1.0.0", Description: "shared",
		Checks: []map[string]any{{
			"id": "sale-price-positive", "assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0},
			"action": "block", "message": "sale_price must be positive",
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	loaded := &domains.Domain{
		ID: "addon-decl", Goal: "price", CaseDefinition: "item", Skill: "x",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Addons:      []string{"price-checks@1.0.0"},
	}
	if _, _, err := f.LoadDomainDefinitionAs(owner.ID, loaded, []model.Person{owner}); err == nil {
		t.Fatal("unreviewed declared add-on should be refused")
	}
	if _, err := f.ReviewAddon(owner.ID, addon.Name, addon.Version); err != nil {
		t.Fatal(err)
	}
	d, cfg, err := f.LoadDomainDefinitionAs(owner.ID, loaded, []model.Person{owner})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, check := range cfg.Checks {
		if check == "sale-price-positive" {
			found = true
		}
	}
	if !found {
		stored, _ := f.getConfig(d.CurrentConfigurationID)
		t.Fatalf("declared pin did not refresh configuration checks %#v", stored.Checks)
	}
}
