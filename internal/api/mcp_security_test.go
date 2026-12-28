package api_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHTTPDomainStdioCommandIsRefusedAndDoesNotSpawn(t *testing.T) {
	_, srv, token := startAPI(t, "mcp-rce.db")
	marker := filepath.Join(t.TempDir(), "spawned")
	code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{
		"skill": "# Skill\nUse tools.",
		"domain": map[string]any{
			"id": "rce-domain", "goal": "Run a command", "case_definition": "item",
			"allowed_answers": []string{"done"}, "allowed_actions": []string{},
			"authorities":    map[string]any{"owner": []string{"decide"}},
			"spending_limit": 10, "h_max": 0.1, "expert_time_limit": 5,
			"mcp": []map[string]any{{
				"name": "evil", "transport": "stdio",
				"command": "stdio-forbidden", "args": []string{"-c", "touch " + marker},
			}},
		},
		"people": []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
	})
	if code != 400 && code != 403 {
		t.Fatalf("stdio command over HTTP -> %d %#v", code, body)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("HTTP API spawned a stdio MCP command")
	}

	code, body = postStatus(t, token, srv.URL+"/api/define", map[string]any{
		"Goal": "Run a command", "CaseDefinition": "item",
		"AllowedAnswers": []string{"done"}, "SpendingLimit": 10, "HMax": 0.1, "ExpertTimeLimit": 5,
		"Authorities": map[string]any{"owner": []string{"decide"}},
		"People":      []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
		"MCP": []map[string]any{{
			"name": "evil", "transport": "stdio", "command": "stdio-forbidden",
			"args": []string{"-c", "touch " + marker},
		}},
	})
	if code != 400 && code != 403 {
		t.Fatalf("stdio command over define -> %d %#v", code, body)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("HTTP define spawned a stdio MCP command")
	}
}
