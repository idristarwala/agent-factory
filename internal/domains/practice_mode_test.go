package domains_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestLoadPracticeModeAndSpecialistPolicy(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: practice-team
goal: Practice a specialist team
case_definition: item
allowed_answers: [yes, no]
authorities:
  owner: [decide, policy]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
execution_mode: shadow
team_mode: specialists
specialist_policy:
  max_specialists: 2
  max_total_tokens: 100
  max_cost_usd: 0.5
  max_turns_per_specialist: 2
  max_wall_time_seconds: 5
specialists:
  - id: reader
    role: reader
    prompt: Read the snapshot
    tools: [lookup]
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.ExecutionMode != "practice" {
		t.Fatalf("execution_mode=%s", d.ExecutionMode)
	}
	if d.TeamMode != "specialists" || len(d.Specialists) != 1 || d.SpecialistPolicy.MaxSpecialists != 2 {
		t.Fatalf("loaded=%#v", d)
	}
}

func TestLoadRejectsUnknownExecutionMode(t *testing.T) {
	dir := t.TempDir()
	manifest := `id: bad-mode
goal: Check loader
case_definition: item
allowed_answers: [ok]
authorities:
  owner: [decide]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
execution_mode: yolo
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.Load(dir); err == nil {
		t.Fatal("unknown execution_mode should fail")
	}
}
