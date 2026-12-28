package domains_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestLoadMultiFieldDomainAndCustomChecks(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: price-records
goal: Correct catalog fields
case_definition: sku
answer_fields:
  - name: sale_price
    type: number
    required: true
  - name: category
    type: enum
    required: true
    enum: [shoes, apparel]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
checks:
  - name: format
  - name: allowed
  - name: citations
  - id: price_positive
    description: Sale price must be above zero
    action: retry
    max_retries: 2
    message: sale_price must be greater than 0
    assert:
      field: sale_price
      op: gt
      value: 0
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\nPropose both fields.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.AnswerFields) != 2 {
		t.Fatalf("answer fields=%#v", d.AnswerFields)
	}
	if len(d.AllowedAnswers) != 0 {
		t.Fatalf("multi-field domain should load without allowed_answers: %#v", d.AllowedAnswers)
	}
}

func TestLoadRejectsInvalidCustomCheck(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: bad-check
goal: Check loader
case_definition: item
allowed_answers: [ok]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
checks:
  - id: bad
    assert:
      field: price
      op: eval
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.Load(dir); err == nil {
		t.Fatal("invalid custom check should fail load")
	}
}
