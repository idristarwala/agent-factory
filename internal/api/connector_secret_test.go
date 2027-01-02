package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

// A server without an encryption key cannot move old credentials out of its
// records, so responses must hide them on their own.
func TestDomainResponsesHideConnectorCredentials(t *testing.T) {
	f, srv, token := startAPI(t, "connector-hidden.db")
	if err := f.Store.Put("domain", "old", model.Domain{
		ID: "old", Goal: "keep",
		ActionTargets: []model.ActionTarget{{Name: "crm", Kind: "http", URL: "https://crm.example", Token: "plain-token", Headers: map[string]string{"X-Key": "plain-header"}}},
		MCP:           []model.MCPServer{{Name: "tools", URL: "https://mcp.example", Headers: map[string]string{"X-Mcp": "plain-mcp"}}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/domains", "/api/domains/old", "/api/status"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "crm.example") || strings.Contains(string(raw), "plain-") {
			t.Errorf("%s -> %d %s", path, resp.StatusCode, raw)
		}
	}
}
