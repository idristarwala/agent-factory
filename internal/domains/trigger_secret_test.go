package domains_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestDomainFileStillDeclaresTriggerSecret(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: hooked
version: "1"
goal: Decide whether a parcel record is complete
case_definition: parcel
allowed_answers: [complete, cannot_answer]
risk: low
spending_limit: 5
h_max: 10
expert_time_limit: 5
triggers:
  - id: hook
    kind: webhook
    secret: from-file
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Check the parcel."), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Triggers) != 1 || d.Triggers[0].Secret != "from-file" {
		t.Fatalf("triggers %#v", d.Triggers)
	}
}
