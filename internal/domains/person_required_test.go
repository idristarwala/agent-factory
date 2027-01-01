package domains_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestLoadPersonRequired(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: routed-records
goal: Route a synthetic record
case_definition: record
answer_fields:
  - name: kind
    type: enum
    required: true
    enum: [rule, judgment]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
person_required:
  modes: [hybrid, human_governed]
  when:
    field: kind
    op: eq
    value: judgment
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\nRoute the record.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.PersonRequired == nil || d.PersonRequired.When["field"] != "kind" {
		t.Fatalf("person_required=%#v", d.PersonRequired)
	}
}

func TestLoadRejectsPersonRequiredWithoutWhen(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: bad-route
goal: Route a synthetic record
case_definition: record
allowed_answers: [ok]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
person_required:
  modes: [hybrid]
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\nRoute the record.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.Load(dir); err == nil {
		t.Fatal("expected person_required without when to fail")
	}
}

func TestLoadRejectsUnknownPersonRequiredField(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: bad-field
goal: Route a synthetic record
case_definition: record
answer_fields:
  - name: kind
    type: enum
    required: true
    enum: [rule, judgment]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
person_required:
  when:
    field: knd
    op: eq
    value: judgment
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\nRoute the record.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.Load(dir); err == nil {
		t.Fatal("expected unknown person_required field to fail")
	}
}
