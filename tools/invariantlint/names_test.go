package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadDomainNames(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{
		"go.mod",
		"examples/claims/domain.yaml",
		"examples/returns/domain.json",
		"examples/dashboards/compose.yaml",
		"benchmarks/phase13/domains/pattern-discovery/domain.yaml",
		"benchmarks/phase13/domains/sensors/domain.yml",
	} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := readDomainNames(filepath.Join(dir, "internal", "x", "x.go"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claims", "returns", "sensors"}; !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}
