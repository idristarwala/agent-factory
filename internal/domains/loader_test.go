package domains_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestStarterTemplatesLoad(t *testing.T) {
	for _, name := range []string{"product-grouping", "support-requests", "health-wellness-claims", "price-records"} {
		d, err := domains.Load(filepath.Join("..", "..", "examples", name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d.Hash == "" || d.Skill == "" || d.HMax <= 0 {
			t.Fatalf("%s incomplete: %#v", name, d)
		}
	}
}

func TestRandomReviewRateZeroAndOmitted(t *testing.T) {
	zeroDir := t.TempDir()
	writeDomainManifest(t, zeroDir, "random_review_rate: 0.0\n")
	zero, err := domains.Load(zeroDir)
	if err != nil {
		t.Fatal(err)
	}
	if zero.RandomReviewRate == nil || *zero.RandomReviewRate != 0 {
		t.Fatalf("explicit 0.0 lost: %#v", zero.RandomReviewRate)
	}
	omitDir := t.TempDir()
	writeDomainManifest(t, omitDir, "")
	omitted, err := domains.Load(omitDir)
	if err != nil {
		t.Fatal(err)
	}
	if omitted.RandomReviewRate != nil {
		t.Fatalf("omitted rate should stay unset, got %#v", omitted.RandomReviewRate)
	}
}

func writeDomainManifest(t *testing.T, dir, extra string) {
	t.Helper()
	body := `id: rate-check
goal: Check review rate
case_definition: item
allowed_answers: [ok]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
` + extra
	if err := osWrite(dir+"/domain.yaml", body); err != nil {
		t.Fatal(err)
	}
	if err := osWrite(dir+"/SKILL.md", "# Skill\nAnswer from evidence.\n"); err != nil {
		t.Fatal(err)
	}
}

func osWrite(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o644)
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

func TestUnknownForecastingToolRefused(t *testing.T) {
	d := &domains.Domain{PatternVocab: model.PatternVocab{Tasks: []string{"forecasting"}, Tools: []string{"forecast_serie"}}}
	if err := domains.ValidateDefinition(d); err == nil || !strings.Contains(err.Error(), "forecast_serie") {
		t.Fatalf("a misspelled tool was accepted: %v", err)
	}
	d.PatternVocab.Tools = []string{"forecast_series"}
	if err := domains.ValidateDefinition(d); err != nil {
		t.Fatalf("a named tool was refused: %v", err)
	}
	d.PatternVocab.Tools = []string{"query_sql", "run_script", "score_anomalies"}
	if err := domains.ValidateDefinition(d); err != nil {
		t.Fatalf("an investigation tool was refused: %v", err)
	}
}

func TestInvestigationDomainNeedsNoAllowedAnswers(t *testing.T) {
	dir := t.TempDir()
	body := "id: scan\ngoal: Find problems\ncase_definition: dataset\nskill: Investigate.\nh_max: 0.05\nexpert_time_limit: 40\nspending_limit: 10\npattern_vocab:\n  tasks: [investigation]\n  tools: [query_sql]\n"
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Investigate the tables.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.AllowedAnswers) != 0 {
		t.Fatalf("investigation domain gained answers: %v", d.AllowedAnswers)
	}
}

func TestLoadDomainParsesMCPEnv(t *testing.T) {
	dir := t.TempDir()
	body := `id: mcp-env-load
goal: load mcp env
case_definition: item
allowed_answers: [ok]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
mcp:
  - name: catalog
    transport: stdio
    command: ./catalog-mcp
    env:
      CATALOG_TOKEN: "${secret:AGENT_FACTORY_SOURCE_SECRET_CATALOG}"
      PLAIN_FLAG: "yes"
    inherit_env: false
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# MCP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.MCP) != 1 || loaded.MCP[0].Env["PLAIN_FLAG"] != "yes" || loaded.MCP[0].Env["CATALOG_TOKEN"] != "${secret:AGENT_FACTORY_SOURCE_SECRET_CATALOG}" {
		t.Fatalf("mcp env %#v", loaded.MCP)
	}
	if loaded.MCP[0].InheritEnv {
		t.Fatal("inherit_env should stay false")
	}
}

func TestInvestigationPackLoadsWithoutCaseFields(t *testing.T) {
	dir := t.TempDir()
	body := `id: open-scan
goal: Find unusual store sales
pattern_vocab:
  tasks: [investigation]
  tools: [query_sql, run_script]
spending_limit: 10
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Investigate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CaseDefinition != "dataset" || loaded.HMax <= 0 || loaded.ExpertTimeLimit <= 0 {
		t.Fatalf("investigation defaults %#v", loaded)
	}
	if len(loaded.AllowedAnswers) != 0 {
		t.Fatalf("answers %#v", loaded.AllowedAnswers)
	}
}

func TestLoadDomainRefusesInvalidMCPEnvNames(t *testing.T) {
	for _, name := range []string{"", "FOO=BAR", "FOO-BAR", "1BAD"} {
		dir := t.TempDir()
		body := fmt.Sprintf(`id: mcp-env-bad
goal: load mcp env
case_definition: item
allowed_answers: [ok]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
mcp:
  - name: catalog
    transport: stdio
    command: ./catalog-mcp
    env:
      %q: "x"
`, name)
		if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# MCP\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := domains.Load(dir); err == nil {
			t.Fatalf("env name %q should be refused", name)
		}
	}
}
