package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDomainRecordsExtendsProvenance(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writeMiniDomain(t, base, "base-pack", "Base goal", "", "# Base skill\n")
	writeMiniDomain(t, child, "child-pack", "Child goal", "../base", "# Child skill\n")
	f := openFactory(t)
	d, cfg, err := f.LoadDomain(child, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "child-pack" || d.Goal != "Child goal" {
		t.Fatalf("domain=%#v", d)
	}
	if d.Provenance == nil || len(d.Provenance.Chain) < 2 {
		t.Fatalf("provenance=%#v", d.Provenance)
	}
	if cfg.Instructions == "" || !strings.Contains(cfg.Instructions, "Base skill") || !strings.Contains(cfg.Instructions, "Child skill") {
		t.Fatalf("instructions=%q", cfg.Instructions)
	}
}

func writeMiniDomain(t *testing.T, dir, id, goal, extends, skill string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "id: " + id + "\ngoal: " + goal + "\ncase_definition: item\nallowed_answers: [ok]\nauthorities:\n  owner: [decide]\nspending_limit: 10\nh_max: 0.1\nexpert_time_limit: 5\n"
	if extends != "" {
		body += "extends: " + extends + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if skill != "" {
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
