package domaintest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/domaintest"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"gopkg.in/yaml.v3"
)

func sensingDir() string {
	return filepath.Join("..", "..", "examples", "exception-sensing")
}

func TestExceptionSensingDomainLoadsAndScores(t *testing.T) {
	dir := sensingDir()
	report, err := domaintest.Run(dir, domaintest.Options{RequireEval: true, MinExactMatch: 0.8, MinCheckPass: 0.8})
	if err != nil {
		t.Fatalf("%v %#v", err, report)
	}
	if !report.OK {
		t.Fatalf("%#v", report)
	}
	loaded, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	need := []string{"is_exception", "exception_code", "duplicate_of", "root_cause", "severity", "owner_role", "resolution_kind"}
	got := map[string]bool{}
	for _, field := range loaded.AnswerFields {
		got[field.Name] = true
	}
	for _, name := range need {
		if !got[name] {
			t.Fatalf("missing answer field %s", name)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "eval-cases.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, needle := range []string{"eval-detect-", "eval-dedup-", "eval-root-", "eval-route-"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("eval-cases.jsonl needs a case covering %s", needle)
		}
	}
}

func TestExceptionSensingTaxonomyAttribution(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(sensingDir(), "taxonomy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tax struct {
		SourceURL string                       `json:"source_url"`
		License   string                       `json:"license"`
		Families  map[string]map[string]string `json:"families"`
	}
	if err := json.Unmarshal(raw, &tax); err != nil {
		t.Fatal(err)
	}
	if tax.SourceURL != "https://www.heizen.work/lab/exception-taxonomy-dataset" {
		t.Fatalf("source_url=%q", tax.SourceURL)
	}
	if tax.License != "CC BY 4.0" {
		t.Fatalf("license=%q", tax.License)
	}
	n := 0
	for _, codes := range tax.Families {
		n += len(codes)
	}
	if n != 24 {
		t.Fatalf("taxonomy has %d codes, want 24", n)
	}
	attr, err := os.ReadFile(filepath.Join(sensingDir(), "ATTRIBUTION.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(attr), "CC BY 4.0") || !strings.Contains(string(attr), "Heizen") {
		t.Fatal("ATTRIBUTION.md must credit Heizen under CC BY 4.0")
	}
}

func TestExceptionSensingRunsInThreeGovernanceModes(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })

	cases := []struct {
		item     string
		signal   string
		judgment bool
		urgent   bool
	}{
		{item: "rule-case", signal: "route-rule"},
		{item: "judgment-case", signal: "route-judgment", judgment: true, urgent: true},
		{item: "stockout-case", signal: "detect-stockout", judgment: true},
	}
	for _, mode := range []string{model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		t.Run(mode, func(t *testing.T) {
			dir := copyDomainWithMode(t, sensingDir(), mode)
			f, err := engine.Open(filepath.Join(t.TempDir(), mode+".db"), providers.NewOffline(), clock.NewFrozen())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "decide", "policy"}}})
			if err != nil {
				t.Fatal(err)
			}
			if d.GovernanceMode != mode {
				t.Fatalf("governance_mode=%q", d.GovernanceMode)
			}

			auto := false
			attended, err := f.AdmitCase(engine.AdmitOptions{
				DomainID: d.ID, ItemID: "attended-" + mode, AutoAdvance: &auto, Question: "route this exception",
			})
			if err != nil {
				t.Fatal(err)
			}
			waitsIntake := mode == model.GovernanceHybrid || mode == model.GovernanceHumanGoverned
			if waitsIntake && attended.Condition != model.CaseWaitingForPerson {
				t.Fatalf("%s attended case should wait for a person, got %s", mode, attended.Condition)
			}
			if !waitsIntake && attended.Condition == model.CaseWaitingForPerson {
				t.Fatalf("autonomous attended case waited for a person")
			}

			labeled, err := engine.LoadLabeledCases(filepath.Join(dir, "eval-cases.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			run, err := f.EvaluateLabeledCases(d.ID, "", filepath.Join(dir, "eval-cases.jsonl"), "offline", labeled)
			if err != nil {
				t.Fatal(err)
			}
			if rate, _ := run.Scorecard["exact_match_rate"].(float64); rate+1e-9 < 0.8 {
				t.Fatalf("%s exact_match_rate=%v", mode, run.Scorecard["exact_match_rate"])
			}

			for _, spec := range cases {
				c, err := f.AdmitCase(engine.AdmitOptions{
					DomainID: d.ID, ItemID: spec.item + "-" + mode, AutoAdvance: &auto, Unattended: true,
					Evidence: []engine.InlineEvidence{
						{Name: "record", Status: model.EvidencePresent, Value: map[string]any{"id": spec.item, "signal": spec.signal}, Source: "ops", Sensitivity: model.SensitivityInternal},
						{Name: "signal", Status: model.EvidencePresent, Value: spec.signal, Source: "ops", Sensitivity: model.SensitivityInternal},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				prop, err := f.Propose(c.ID, "")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Check(prop.ID, nil); err != nil {
					t.Fatal(err)
				}
				raw, err := f.Store.Get("case", c.ID)
				if err != nil || raw == nil {
					t.Fatalf("load case: %v", err)
				}
				encoded, err := json.Marshal(raw)
				if err != nil {
					t.Fatal(err)
				}
				var got model.Case
				if err := json.Unmarshal(encoded, &got); err != nil {
					t.Fatal(err)
				}
				needsPerson := waitsIntake && (spec.judgment || spec.urgent)
				if needsPerson && got.Condition != model.CaseWaitingForPerson {
					t.Fatalf("%s %s should wait for a person, got %s answer=%v", mode, spec.item, got.Condition, prop.Answer)
				}
				if !needsPerson && mode == model.GovernanceAutonomous && spec.signal == "route-rule" {
					// Autonomous rule work still records a proposal; it must not stall on intake.
					if got.IntakeStatus == model.IntakeStatusPending {
						t.Fatalf("autonomous rule case stuck in intake")
					}
				}
			}
		})
	}
}

func TestExceptionSensingFeedbackCannotWidenAuthority(t *testing.T) {
	loaded, err := domains.Load(sensingDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Authorities["expert"]; !ok {
		t.Fatal("expert authority missing")
	}
	for _, acts := range loaded.Authorities {
		for _, act := range acts {
			if act == "policy" && loaded.Authorities["expert"] != nil {
				for _, expertAct := range loaded.Authorities["expert"] {
					if expertAct == "policy" {
						t.Fatal("expert must not hold policy authority")
					}
				}
			}
		}
	}
	skill := loaded.Skill
	if !strings.Contains(skill, "Feedback must not widen authority") {
		t.Fatal("SKILL.md must say feedback cannot widen authority")
	}
}

func copyDomainWithMode(t *testing.T, src, mode string) string {
	t.Helper()
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name() == "domain.yaml" {
			var doc map[string]any
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			doc["governance_mode"] = mode
			raw, err = yaml.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dst, entry.Name()), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}
