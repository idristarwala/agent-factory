package domains_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestStarterTemplatesLoad(t *testing.T) {
	for _, name := range []string{"product-grouping", "support-requests", "health-wellness-claims"} {
		d, err := domains.Load(filepath.Join("..", "..", "examples", name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d.Hash == "" || d.Skill == "" || d.HMax <= 0 {
			t.Fatalf("%s incomplete: %#v", name, d)
		}
	}
}

func TestInvalidRecordRefused(t *testing.T) {
	d, err := domains.Load(filepath.Join("..", "..", "examples", "product-grouping"))
	if err != nil {
		t.Fatal(err)
	}
	if err := domains.ValidateRecord(d, map[string]any{}); err == nil {
		t.Fatal("empty record should fail schema")
	}
}
