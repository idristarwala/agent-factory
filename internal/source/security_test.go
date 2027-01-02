package source

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	_ "modernc.org/sqlite"
)

func TestExpandHeadersNeverExpandsRenderOutput(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-secret")
	t.Setenv("AGENT_FACTORY_SOURCE_SECRET_CATALOG", "allowed-secret")
	headers := ExpandHeaders(map[string]string{
		"Authorization": "Bearer ${AGENT_FACTORY_SOURCE_SECRET_CATALOG}",
		"X-User":        "{{input.user}}",
		"X-Blocked":     "${OPENAI_API_KEY}",
	}, Request{Input: map[string]any{"user": "${OPENAI_API_KEY}"}})
	if headers["Authorization"] != "Bearer allowed-secret" {
		t.Fatalf("allowlisted secret missing: %#v", headers)
	}
	if headers["X-User"] != "${OPENAI_API_KEY}" {
		t.Fatalf("render output was expanded: %#v", headers)
	}
	if headers["X-Blocked"] != "" {
		t.Fatalf("disallowed env expanded: %#v", headers)
	}
}

func TestRenderURLEscapesCaseInput(t *testing.T) {
	got := RenderURL("https://example.test/items/{{input.sku}}?q={{input.q}}", Request{
		Input: map[string]any{"sku": "a/b", "q": "x y&z=1"},
	})
	if strings.Contains(got, "a/b") || strings.Contains(got, "x y") || !strings.Contains(got, "a%2Fb") {
		t.Fatalf("url was not escaped: %s", got)
	}
}

func TestGraphQLQueryRejectsRender(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("graphql query with templates must not be sent")
	}))
	defer srv.Close()
	decl := NewDeclarative([]Spec{{
		Name: "gql", Kind: KindGraphQL, URL: srv.URL, Method: "POST",
		Query: `query { item(id: "{{input.id}}") { price } }`,
	}})
	decl.Policy = egress.LoopbackForTest()
	if decl.LookupRequest(Request{Fact: "gql", Input: map[string]any{"id": "1"}}).Status != model.EvidenceFailed {
		t.Fatal("templated graphql query should fail")
	}
}

func TestSQLRejectsProcessDatabaseEnv(t *testing.T) {
	if _, err := ParseSpec(map[string]any{"name": "db", "kind": "sql", "dsn_env": "DATABASE_URL", "query": "SELECT 1"}); err == nil {
		t.Fatal("DATABASE_URL must be refused")
	}
	if _, err := ParseSpec(map[string]any{"name": "db", "kind": "sql", "dsn_env": "AGENT_FACTORY_DB", "query": "SELECT 1"}); err == nil {
		t.Fatal("AGENT_FACTORY_DB must be refused")
	}
	if _, err := ParseSpec(map[string]any{"name": "db", "kind": "sql", "dsn_env": "AGENT_FACTORY_SOURCE_DSN_OK", "query": "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLReturnsMultipleRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "facts.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE stock (sku TEXT, qty INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO stock(sku, qty) VALUES ('A1', 4), ('A1', 5)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_DSN_STOCK", path)
	decl := NewDeclarative([]Spec{{
		Name: "rows", Kind: KindSQL, DSNEnv: "AGENT_FACTORY_SOURCE_DSN_STOCK",
		Query: "SELECT sku, qty FROM stock WHERE sku = ?", Args: []string{"A1"},
	}})
	defer decl.Close()
	got := decl.LookupRequest(Request{Fact: "rows"})
	if got.Status != model.EvidencePresent {
		t.Fatalf("lookup=%#v", got)
	}
	rows, ok := got.Value.([]map[string]any)
	if !ok || len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %#v", got.Value)
	}
}

func TestSQLLookupBlocksDisallowedDSNEnv(t *testing.T) {
	t.Setenv("DATABASE_URL", "file:should-not-open")
	decl := NewDeclarative([]Spec{{Name: "row", Kind: KindSQL, DSNEnv: "DATABASE_URL", Query: "SELECT 1"}})
	if decl.LookupRequest(Request{Fact: "row"}).Status != model.EvidenceFailed {
		t.Fatal("DATABASE_URL lookup should fail")
	}
}

func TestHTTPHeaderDoesNotExfiltrateProcessSecret(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-leaked")
	var saw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw = r.Header.Get("X-User")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()
	decl := NewDeclarative([]Spec{{
		Name: "item", Kind: KindHTTP, URL: srv.URL, Method: "GET",
		Headers: map[string]string{"X-User": "{{input.user}}"},
	}})
	decl.Policy = egress.LoopbackForTest()
	_ = decl.LookupRequest(Request{Fact: "item", Input: map[string]any{"user": "${OPENAI_API_KEY}"}})
	if saw == "sk-leaked" || strings.Contains(saw, "sk-leaked") {
		t.Fatalf("secret leaked in header %q", saw)
	}
	if saw != "${OPENAI_API_KEY}" {
		t.Fatalf("header=%q", saw)
	}
}

func TestHTTPSourceCarriesTheTraceAndNoBaggage(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()
	decl := NewDeclarative([]Spec{{Name: "item", Kind: KindHTTP, URL: srv.URL, Method: "GET"}})
	decl.Policy = egress.LoopbackForTest()
	ctx, span := obs.Start(obs.WithCaseID(context.Background(), "case-1"), "source.lookup")
	defer span.End()
	_ = decl.LookupRequest(Request{Fact: "item", Context: ctx})
	if got.Get("traceparent") != span.Traceparent() || got.Get("baggage") != "" {
		t.Fatalf("traceparent %q, baggage %q", got.Get("traceparent"), got.Get("baggage"))
	}
}

func TestAllowedEnvHelpers(t *testing.T) {
	if AllowedDSNEnv("DATABASE_URL") || AllowedSecretEnv("OPENAI_API_KEY") {
		t.Fatal("process secrets must stay blocked")
	}
	if !AllowedSecretEnv("AGENT_FACTORY_SOURCE_SECRET_X") || !AllowedDSNEnv("AGENT_FACTORY_SOURCE_DSN_X") {
		t.Fatal("allowlisted prefixes should pass")
	}
	_ = os.Getenv
}
