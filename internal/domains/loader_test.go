package domains_test

import (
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
}
