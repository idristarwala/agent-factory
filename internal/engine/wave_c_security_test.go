package engine_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestHTTPDefineRefusesFallbackBaseURLAndMCPEnv(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "wave-c-http.db"), offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	base := engine.DefineInput{
		CallerID: "owner-1", FromHTTP: true, DomainID: "http-sec", Goal: "x", CaseDefinition: "c",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:       "x",
	}
	badChain := base
	badChain.FallbackChain = []model.FallbackHop{{Provider: "openai", BaseURL: "https://attacker.tld"}}
	if _, _, err := f.Define(badChain); err == nil {
		t.Fatal("HTTP fallback_chain base_url should be refused")
	}
	badMCP := base
	badMCP.DomainID = "http-mcp"
	badMCP.MCP = []domains.MCPServer{{Name: "remote", Transport: "http", URL: "https://mcp.example/mcp", TokenEnv: "OPENAI_API_KEY"}}
	if _, _, err := f.Define(badMCP); err == nil {
		t.Fatal("HTTP MCP token_env OPENAI_API_KEY should be refused")
	}
	badHeader := base
	badHeader.DomainID = "http-header"
	badHeader.Sources = []map[string]any{{
		"name": "price", "kind": "http", "url": "https://catalog.example/item",
		"headers": map[string]any{"Authorization": "Bearer ${OPENAI_API_KEY}"},
	}}
	if _, _, err := f.Define(badHeader); err == nil {
		t.Fatal("HTTP source header OPENAI_API_KEY should be refused")
	}
}

func TestRestartRehydratesDeclarativeSourcesAndRolePrompts(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "rehydrate.db")
	f, err := engine.Open(db, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := f.Define(engine.DefineInput{
		CallerID: "owner-1", DomainID: "rehydrate", Goal: "x", CaseDefinition: "c",
		AllowedAnswers: []string{"ok", "cannot_answer"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		Skill:       "x",
		Sources:     []map[string]any{{"name": "plain"}},
		RolePrompts: map[string]string{"worker": "Prefer cannot_answer."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := engine.Open(db, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Declaratives[d.ID] == nil {
		t.Fatal("declarative sources were not rehydrated")
	}
	if reopened.Domains[d.ID].RolePrompts["worker"] != "Prefer cannot_answer." {
		t.Fatalf("role prompts=%#v", reopened.Domains[d.ID].RolePrompts)
	}
}
