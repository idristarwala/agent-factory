package domains

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDetectorScoreYAMLRoundTripAndIDValidation(t *testing.T) {
	dir := t.TempDir()
	yamlDoc := `id: det-yaml-test
version: "0.1.0"
goal: discover anomalies
case_definition: dataset
allowed_answers: ["yes", "no"]
risk: low
h_max: 0.05
spending_limit: 10
expert_time_limit: 10
authorities:
  owner: ["decide", "policy"]
sources:
  - name: sales
checks:
  - name: format
pattern_vocab:
  slice_keys: ["store_id"]
  mechanisms: ["zero_run"]
  detectors:
    - id: zero_run_v1
      version: 1
      kind: sql
      mechanism: zero_run
      metric: sales
      code: "SELECT store_id, COUNT(*) AS support FROM records WHERE sales <= 0.5 GROUP BY store_id"
      scores:
        - version: 1
          train_score: 0.5
          holdout_score: 0.7
          baseline_score: 0.1
          lift: 0.6
          holdout_split: chronological
          evaluated_at: "2027-01-02T00:00:00Z"
          kept: true
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(yamlDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Check sales zero runs."), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(d.PatternVocab.Detectors) != 1 || len(d.PatternVocab.Detectors[0].Scores) != 1 {
		t.Fatalf("expected 1 detector with 1 score, got %+v", d.PatternVocab.Detectors)
	}
	sc := d.PatternVocab.Detectors[0].Scores[0]
	if sc.TrainScore != 0.5 || sc.HoldoutScore != 0.7 || sc.Lift != 0.6 || !sc.Kept {
		t.Fatalf("expected YAML scores preserved (0.5/0.7/0.6/true), got %+v", sc)
	}

	// Invalid detector ID with spaces/punctuation is refused.
	bad := *d
	bad.PatternVocab.Detectors = []model.PatternDetector{{
		ID: "my zero run!", Kind: "sql", Mechanism: "zero_run", Code: "SELECT store_id FROM records WHERE sales <= 0.5",
	}}
	if err := ValidateDefinition(&bad); err == nil {
		t.Fatalf("expected invalid detector id 'my zero run!' to fail ValidateDefinition")
	}

	// Duplicate detector IDs are refused.
	dup := *d
	dup.PatternVocab.Detectors = []model.PatternDetector{
		{ID: "dup_det", Kind: "sql", Mechanism: "zero_run", Code: "SELECT store_id FROM records WHERE sales <= 0.5"},
		{ID: "dup_det", Kind: "sql", Mechanism: "zero_run", Code: "SELECT store_id FROM records WHERE sales = 0"},
	}
	if err := ValidateDefinition(&dup); err == nil {
		t.Fatalf("expected duplicate detector id to fail ValidateDefinition")
	}
}
