package api_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDomainExtendsProvenanceOverHTTP(t *testing.T) {
	_, srv, token := startAPI(t, "extends.db")
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writeExtendsDomain(t, base, "api-base", "Base goal", "", "# Base skill\n")
	writeExtendsDomain(t, child, "api-child", "Child goal", "../base", "# Child skill\n")
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": child})
	domain := loaded["domain"].(map[string]any)
	if domain["id"] != "api-child" {
		t.Fatalf("domain=%#v", domain)
	}
	prov, _ := domain["provenance"].(map[string]any)
	chain, _ := prov["chain"].([]any)
	if len(chain) < 2 {
		t.Fatalf("provenance=%#v", domain["provenance"])
	}
	got := get(t, token, srv.URL+"/api/domains/api-child").(map[string]any)
	if got["provenance"] == nil {
		t.Fatalf("GET domain missing provenance: %#v", got)
	}
}

func writeExtendsDomain(t *testing.T, dir, id, goal, extends, skill string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "id: " + id + "\ngoal: " + goal + "\ncase_definition: item\nallowed_answers: [ok]\nauthorities:\n  owner: [decide]\nspending_limit: 10\nh_max: 0.1\nexpert_time_limit: 5\n"
	if extends != "" {
		body += "extends: " + extends + "\n"
	}
	mustWrite(t, filepath.Join(dir, "domain.yaml"), body)
	if skill != "" {
		mustWrite(t, filepath.Join(dir, "SKILL.md"), skill)
	}
}
