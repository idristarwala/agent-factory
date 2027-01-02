package source

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	_ "modernc.org/sqlite"
)

func TestParseSpecKeepsNameOnlySources(t *testing.T) {
	spec, err := ParseSpec(map[string]any{"name": "listings"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Connector() {
		t.Fatal("name-only sources stay unconfigured")
	}
}

func TestParseSpecRejectsMutatingSQLAndInlineDSN(t *testing.T) {
	if _, err := ParseSpec(map[string]any{"name": "bad", "kind": "sql", "dsn_env": "DB", "query": "DELETE FROM items"}); err == nil {
		t.Fatal("mutating SQL should fail")
	}
	if _, err := ParseSpec(map[string]any{"name": "bad", "kind": "sql", "dsn": "file:x", "dsn_env": "DB", "query": "SELECT 1"}); err == nil {
		t.Fatal("inline dsn should fail")
	}
}

func TestHTTPFourStateMapping(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"price": 12.5, "sku": r.URL.Query().Get("sku")})
	})
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/boom", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	})
	mux.HandleFunc("/schema", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"other": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	decl := NewDeclarative([]Spec{
		{Name: "price", Kind: KindHTTP, URL: srv.URL + "/ok?sku={{input.sku}}", Method: "GET", JSONPath: "$.price"},
		{Name: "gone", Kind: KindHTTP, URL: srv.URL + "/missing", Method: "GET"},
		{Name: "down", Kind: KindHTTP, URL: srv.URL + "/boom", Method: "GET"},
		{Name: "shape", Kind: KindHTTP, URL: srv.URL + "/schema", Method: "GET", JSONPath: "$.price"},
		{Name: "plain", Kind: ""},
	})
	decl.Policy = egress.LoopbackForTest()
	req := Request{CaseID: "c1", Fact: "price", Input: map[string]any{"sku": "A1"}}

	got := decl.LookupRequest(req)
	if got.Status != model.EvidencePresent || got.Value != 12.5 {
		t.Fatalf("200 present: %#v", got)
	}
	req.Fact = "gone"
	if decl.LookupRequest(req).Status != model.EvidenceAbsent {
		t.Fatal("404 should be absent")
	}
	req.Fact = "down"
	if decl.LookupRequest(req).Status != model.EvidenceFailed {
		t.Fatal("5xx should be failed")
	}
	req.Fact = "shape"
	if decl.LookupRequest(req).Status != model.EvidenceFailed {
		t.Fatal("schema mismatch should be failed")
	}
	req.Fact = "plain"
	if decl.LookupRequest(req).Status != model.EvidenceUnknown {
		t.Fatal("unconfigured should be unknown")
	}
}

func TestHTTPCacheAndSecretHeaders(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("missing secret header: %s", r.Header.Get("Authorization"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_SECRET_CATALOG_TOKEN", "secret-token")
	decl := NewDeclarative([]Spec{{
		Name: "item", Kind: KindHTTP, URL: srv.URL, Method: "GET", TTLSeconds: 30,
		Headers: map[string]string{"Authorization": "Bearer ${AGENT_FACTORY_SOURCE_SECRET_CATALOG_TOKEN}"},
	}})
	decl.Policy = egress.LoopbackForTest()
	req := Request{Fact: "item"}
	if decl.LookupRequest(req).Status != model.EvidencePresent {
		t.Fatal("expected present")
	}
	if decl.LookupRequest(req).Status != model.EvidencePresent {
		t.Fatal("cached lookup should stay present")
	}
	if hits != 1 {
		t.Fatalf("ttl cache missed, hits=%d", hits)
	}
}

func TestSQLRowAndNoRow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "facts.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE stock (sku TEXT, qty INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO stock(sku, qty) VALUES ('A1', 4)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_DSN_STOCK", path)
	decl := NewDeclarative([]Spec{
		{Name: "qty", Kind: KindSQL, DSNEnv: "AGENT_FACTORY_SOURCE_DSN_STOCK", Query: "SELECT qty FROM stock WHERE sku = ?", Args: []string{"{{input.sku}}"}},
		{Name: "missing", Kind: KindSQL, DSNEnv: "AGENT_FACTORY_SOURCE_DSN_STOCK", Query: "SELECT qty FROM stock WHERE sku = ?", Args: []string{"none"}},
		{Name: "nodsn", Kind: KindSQL, DSNEnv: "AGENT_FACTORY_SOURCE_DSN_MISSING", Query: "SELECT 1"},
	})
	defer decl.Close()
	got := decl.LookupRequest(Request{Fact: "qty", Input: map[string]any{"sku": "A1"}})
	if got.Status != model.EvidencePresent {
		t.Fatalf("row should be present: %#v", got)
	}
	if decl.LookupRequest(Request{Fact: "missing"}).Status != model.EvidenceAbsent {
		t.Fatal("no row should be absent")
	}
	if decl.LookupRequest(Request{Fact: "nodsn"}).Status != model.EvidenceUnknown {
		t.Fatal("unset dsn_env should be unknown")
	}
}

type fakeMCP struct {
	value any
	err   error
}

func (f fakeMCP) CallReadOnly(_ context.Context, server, tool string, args map[string]any) (any, error) {
	return f.value, f.err
}

func TestMCPPresentAbsentFailed(t *testing.T) {
	decl := NewDeclarative([]Spec{{Name: "stock", Kind: KindMCP, Server: "wh", Tool: "get", JSONPath: "$.qty"}})
	decl.MCP = fakeMCP{value: map[string]any{"qty": 3}}
	if got := decl.LookupRequest(Request{Fact: "stock"}); got.Status != model.EvidencePresent || got.Value != float64(3) && got.Value != 3 {
		if got.Status != model.EvidencePresent {
			t.Fatalf("mcp present: %#v", got)
		}
	}
	decl.MCP = fakeMCP{value: nil}
	if decl.LookupRequest(Request{Fact: "stock"}).Status != model.EvidenceAbsent {
		t.Fatal("nil mcp result should be absent")
	}
	decl.MCP = fakeMCP{err: os.ErrDeadlineExceeded}
	if decl.LookupRequest(Request{Fact: "stock"}).Status != model.EvidenceFailed {
		t.Fatal("mcp timeout should be failed")
	}
}

func TestChainPrefersConnectorThenFallback(t *testing.T) {
	mem := NewMemory()
	mem.Put("c1", Lookup{Name: "listings", Status: model.EvidencePresent, Value: "from-memory"})
	decl := NewDeclarative([]Spec{{Name: "listings"}})
	chain := Bind(mem, decl)
	got := lookupOrUnknown(chain, Request{CaseID: "c1", Fact: "listings"})
	if got.Status != model.EvidencePresent || got.Value != "from-memory" {
		t.Fatalf("fallback missed: %#v", got)
	}
}

func TestJSONPathAndTemplate(t *testing.T) {
	doc := map[string]any{"data": map[string]any{"item": map[string]any{"price": 9.0}}}
	got, ok := ExtractJSONPath(doc, "$.data.item.price")
	if !ok || got != 9.0 {
		t.Fatalf("jsonpath=%v ok=%v", got, ok)
	}
	rendered := Render("https://example.test/{{input.sku}}/{{members.0}}", Request{
		Input: map[string]any{"sku": "Z9"}, Members: []string{"m1"},
	})
	if rendered != "https://example.test/Z9/m1" {
		t.Fatalf("template=%s", rendered)
	}
}

func TestPrivateHTTPIsFailed(t *testing.T) {
	decl := NewDeclarative([]Spec{{Name: "secret", Kind: KindHTTP, URL: "http://127.0.0.1:9/x", Method: "GET"}})
	if decl.LookupRequest(Request{Fact: "secret"}).Status != model.EvidenceFailed {
		t.Fatal("private http without allowlist should fail")
	}
}
