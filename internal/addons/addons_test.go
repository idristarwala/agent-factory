package addons_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/addons"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestValidateAddonPackage(t *testing.T) {
	pkg, err := addons.Validate(model.AddonPackage{
		Name: "price-checks", Version: "1.0.0", Description: "shared checks",
		Checks: []map[string]any{{
			"id": "price-positive", "assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0},
			"action": "block", "message": "sale_price must be positive",
		}},
		Tools: []model.AddonTool{{
			Name: "lookup", Kind: "http", URL: "https://tools.example/lookup", ReadOnly: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Checksum == "" {
		t.Fatal("expected digest")
	}
}

func TestValidateRefusesStdioAndBadSemver(t *testing.T) {
	if _, err := addons.Validate(model.AddonPackage{Name: "Bad_Name", Version: "1.0.0"}); err == nil {
		t.Fatal("expected name refusal")
	}
	if _, err := addons.Validate(model.AddonPackage{Name: "ok-addon", Version: "1"}); err == nil {
		t.Fatal("expected semver refusal")
	}
	if _, err := addons.Validate(model.AddonPackage{
		Name: "ok-addon", Version: "1.0.0",
		Tools: []model.AddonTool{{Name: "shell", Kind: "mcp", Transport: "stdio", Command: "bash", URL: "https://tools.example"}},
	}); err == nil {
		t.Fatal("expected stdio refusal")
	}
}

func TestLoadAddonFolder(t *testing.T) {
	dir := t.TempDir()
	body := []byte("name: catalog-tools\nversion: 1.2.3\ndescription: catalog helpers\nchecks: []\ntools:\n  - name: lookup\n    kind: http\n    url: https://tools.example/lookup\n    read_only: true\n")
	if err := os.WriteFile(filepath.Join(dir, "addon.yaml"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, err := addons.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Name != "catalog-tools" || pkg.Version != "1.2.3" {
		t.Fatalf("%#v", pkg)
	}
}
