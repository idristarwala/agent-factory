package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestFindingSubmitQueryAndSecurity(t *testing.T) {
	f, srv, token := startAPI(t, "wave120-findings.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	code, body := postStatus(t, "", srv.URL+"/api/findings", map[string]any{"domain_id": "catalog-cleanup", "statement": "x", "dataset_ref": "ext"})
	if code != 401 {
		t.Fatalf("unauthenticated submit -> %d %#v", code, body)
	}
	created := post(t, token, srv.URL+"/api/findings", map[string]any{
		"domain_id": "catalog-cleanup", "statement": "Merged clusters share a supplier", "slice": "acme",
		"dataset_ref": "external-catalog", "supporting": []map[string]any{{"ref": "row-1", "note": "token=SECRET"}},
		"statistics": map[string]any{"p_value": 0.01, "statistic": 3.2}, "idempotency_key": "find-1",
	})
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("finding=%#v", created)
	}
	if created["untrusted_source"] != true {
		t.Fatalf("expected untrusted: %#v", created)
	}
	dup := post(t, token, srv.URL+"/api/findings", map[string]any{
		"domain_id": "catalog-cleanup", "statement": "Merged clusters share a supplier", "dataset_ref": "external-catalog",
		"supporting": []map[string]any{{"ref": "row-1"}}, "idempotency_key": "find-1",
	})
	if dup["id"] != id {
		t.Fatalf("idempotency %#v", dup)
	}
	got, _ := get(t, token, srv.URL+"/api/findings/"+id).(map[string]any)
	if got["id"] != id {
		t.Fatalf("get=%#v", got)
	}
	code, refused := postStatus(t, token, srv.URL+"/api/findings", map[string]any{
		"domain_id": "catalog-cleanup", "statement": "activate me", "dataset_ref": "ext", "activate": true,
	})
	if code == 200 {
		t.Fatalf("activate should fail: %#v", refused)
	}
	code, missing := postStatus(t, token, srv.URL+"/api/findings", map[string]any{"domain_id": "catalog-cleanup", "statement": "no evidence"})
	if code == 200 {
		t.Fatalf("missing evidence should fail: %#v", missing)
	}
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	scoped, err := f.IssueNamedToken("owner-1", "clerk-1", "clerk-findings", []string{"decide"}, "")
	if err != nil {
		t.Fatal(err)
	}
	code, denied := postStatus(t, scoped.Token, srv.URL+"/api/findings", map[string]any{
		"domain_id": "catalog-cleanup", "statement": "nope", "dataset_ref": "ext",
	})
	if code == 200 {
		t.Fatalf("missing findings scope should fail: %#v", denied)
	}
	listed := get(t, token, srv.URL+"/api/patterns")
	if listed == nil {
		t.Fatal("pattern list missing")
	}
}

func TestMCPSubmitFindingRequiresAuth(t *testing.T) {
	_, srv, token := startAPI(t, "wave120-mcp.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": dir})
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "submit_finding", "arguments": map[string]any{"domain_id": "catalog-cleanup", "statement": "mcp", "dataset_ref": "ext", "supporting": []map[string]any{{"ref": "r1"}}},
	}})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/mcp", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated MCP -> %d", resp.StatusCode)
	}
	ok := post(t, token, srv.URL+"/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "submit_finding", "arguments": map[string]any{"domain_id": "catalog-cleanup", "statement": "mcp finding", "dataset_ref": "ext", "supporting": []map[string]any{{"ref": "r1"}}},
	}})
	if ok["result"] == nil {
		t.Fatalf("mcp submit=%#v", ok)
	}
}
