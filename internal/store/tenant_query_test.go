package store_test

import (
	"os"
	"strings"
	"testing"
)

func TestTenantScopingDoesNotSliceSQL(t *testing.T) {
	raw, err := os.ReadFile("tenant.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, banned := range []string{"tenantClauseIndex", "func (s *Store) withTenant"} {
		if strings.Contains(text, banned) {
			t.Fatalf("tenant scoping still uses %s", banned)
		}
	}
	if !strings.Contains(text, "func (s *Store) bindTenant") {
		t.Fatal("typed tenant helper bindTenant is missing")
	}
}
