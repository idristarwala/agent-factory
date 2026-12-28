package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestColdVerifierConfirmAndReject(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Arbiter:          model.ArbiterConfig{ColdVerifier: true, MaxContestRounds: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.ColdVerifierVerdict != "confirm" {
		t.Fatalf("verdict=%s claims=%#v", prop.ColdVerifierVerdict, prop.ColdVerifierClaims)
	}

	f2, err := engine.Open(filepath.Join(t.TempDir(), "reject.db"), offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f2.Close() })
	_ = f2.RegisterPerson(owner())
	d2, _, err := f2.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Arbiter:          model.ArbiterConfig{ColdVerifier: true, OfflineVerdict: "reject", MaxContestRounds: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f2, d2.ID)
	c2, _ := f2.Admit(d2.ID, "parcel-1", nil, "")
	_, _ = f2.Observe(c2.ID, nil)
	rejected, err := f2.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if rejected.ColdVerifierVerdict != "reject" || !rejected.Flagged {
		t.Fatalf("rejected=%#v", rejected)
	}
}

func TestCodeModeEnabledDomainRunsSandboxedScript(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		CodeMode:         model.CodeModeConfig{Enabled: true, TimeoutMS: 2000, CPUSeconds: 2, MemoryMB: 2048},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !d.CodeMode.Enabled {
		t.Fatal("code_mode should persist on the domain")
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestRolePromptsLoadFromDomainFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(`
id: prompt-pack
goal: Decide completeness
case_definition: parcel
allowed_answers: [complete, cannot_answer]
allowed_actions: [mark]
authorities:
  owner: [decide, act, policy]
risk: low
spending_limit: 20
h_max: 0.1
expert_time_limit: 10
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("Answer from evidence.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompts", "worker.md"), []byte("Prefer cannot_answer when unsure.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompts", "steward.md"), []byte("Keep lesson statements narrow.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := openFactory(t)
	d, _, err := f.LoadDomainAs("owner-1", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded := f.Domains[d.ID]
	if loaded.RolePrompts["worker"] == "" || loaded.RolePrompts["steward"] == "" {
		t.Fatalf("prompts=%#v", loaded.RolePrompts)
	}
}
