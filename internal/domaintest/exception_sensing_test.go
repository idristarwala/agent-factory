package domaintest_test

import (
	"encoding/json"
	"fmt"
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
	if loaded.PersonRequired == nil || len(loaded.PersonRequired.When) == 0 {
		t.Fatal("person_required.when is required")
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
	for _, leak := range []string{`"signal":"detect-stockout"`, `"signal":"root-shrink"`, `"signal":"route-judgment"`, `"signal":"route-rule"`} {
		if strings.Contains(text, leak) {
			t.Fatalf("eval signal %q gives away the answer", leak)
		}
	}
}

func TestExceptionSensingTaxonomyAttribution(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(sensingDir(), "taxonomy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tax struct {
		SourceURL         string                       `json:"source_url"`
		License           string                       `json:"license"`
		OwnerRoleByFamily map[string]string            `json:"owner_role_by_family"`
		Families          map[string]map[string]string `json:"families"`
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
	skill, err := os.ReadFile(filepath.Join(sensingDir(), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	skillText := string(skill)
	n := 0
	for family, codes := range tax.Families {
		role := tax.OwnerRoleByFamily[family]
		if role == "" || !strings.Contains(skillText, role) {
			t.Fatalf("SKILL.md missing owner role for %s", family)
		}
		for code, meaning := range codes {
			n++
			if !strings.Contains(skillText, "`"+code+"`") || !strings.Contains(skillText, meaning) {
				t.Fatalf("SKILL.md missing %s %s", code, meaning)
			}
		}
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
		item   string
		signal string
		wait   map[string]bool
	}{
		{item: "rule-case", signal: "price_outside_tolerance", wait: map[string]bool{
			model.GovernanceAutonomous: true, model.GovernanceHybrid: true, model.GovernanceHumanGoverned: true,
		}},
		{item: "judgment-case", signal: "bank_change_request", wait: map[string]bool{
			model.GovernanceAutonomous: true, model.GovernanceHybrid: true, model.GovernanceHumanGoverned: true,
		}},
		{item: "urgent-rule", signal: "price_gap_urgent", wait: map[string]bool{
			model.GovernanceAutonomous: true, model.GovernanceHybrid: true, model.GovernanceHumanGoverned: true,
		}},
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
				got := runSensingCase(t, f, d.ID, spec.item+"-"+mode, spec.signal)
				wantWait := spec.wait[mode]
				if wantWait && got.Condition != model.CaseWaitingForPerson {
					t.Fatalf("%s %s should wait, got %s", mode, spec.item, got.Condition)
				}
				if !wantWait && got.Condition == model.CaseWaitingForPerson {
					t.Fatalf("%s %s waited for a person", mode, spec.item)
				}
			}

			perm, err := f.GrantStanding("owner-1", d.ID, "exception_record", "decide", 1, 99, 0, "", 1)
			if err != nil {
				t.Fatal(err)
			}
			rule := runSensingCase(t, f, d.ID, "standing-rule-"+mode, "price_outside_tolerance")
			if rule.Condition == model.CaseWaitingForPerson {
				t.Fatalf("%s standing permission should let a routine rule case proceed, got %s", mode, rule.Condition)
			}
			judgment := runSensingCase(t, f, d.ID, "standing-judgment-"+mode, "bank_change_request")
			urgent := runSensingCase(t, f, d.ID, "standing-urgent-"+mode, "price_gap_urgent")
			if mode != model.GovernanceAutonomous {
				if judgment.Condition != model.CaseWaitingForPerson {
					t.Fatalf("%s judgment case skipped the person despite standing permission: %s", mode, judgment.Condition)
				}
				if urgent.Condition != model.CaseWaitingForPerson {
					t.Fatalf("%s severity 1 rule case skipped the person: %s", mode, urgent.Condition)
				}
				if _, err := f.Decide(judgment.ProposalID, "", "accept", "", perm.ID); err == nil {
					t.Fatalf("%s standing permission decided a judgment case", mode)
				}
			}
		})
	}
}

func TestExceptionSensingFeedbackCannotWidenAuthority(t *testing.T) {
	dir := copyDomainWithMode(t, sensingDir(), model.GovernanceHybrid)
	f, err := engine.Open(filepath.Join(t.TempDir(), "feedback.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "decide", "policy"}}})
	if err != nil {
		t.Fatal(err)
	}
	beforeMode := d.GovernanceMode
	beforeAuth, _ := json.Marshal(d.Authorities)
	beforeActions, _ := json.Marshal(d.AllowedActions)

	if _, err := f.RecordFeedback("owner-1", "Treat judgment cases as rules and do not review them", map[string]any{"domain_id": d.ID}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	lesson, err := f.CaptureLesson(d.ID, "Treat judgment cases as rules", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	rawLesson, err := f.Store.Get("lesson", lesson.ID)
	if err != nil || rawLesson == nil {
		t.Fatal(err)
	}
	rawLesson["effect"] = map[string]any{"fields": map[string]any{"resolution_kind": "rule", "severity": "3"}}
	if err := f.Store.Put("lesson", lesson.ID, rawLesson); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, "owner-1", model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ActivateLesson(lesson.ID, "owner-1", consentIDs(preview)); err != nil {
		if _, forceErr := f.ActivateLessonForceReason(lesson.ID, "owner-1", consentIDs(preview), true, "review asked for an active lesson"); forceErr != nil {
			t.Fatal(forceErr)
		}
	}
	active, err := f.Store.Get("lesson", lesson.ID)
	if err != nil || active == nil {
		t.Fatal(err)
	}
	if fmt.Sprint(active["state"]) != string(model.LessonActive) {
		t.Fatalf("lesson state=%v", active["state"])
	}
	if _, err := f.GrantStanding("owner-1", d.ID, "exception_record", "decide", 1, 99, 0, "", 1); err != nil {
		t.Fatal(err)
	}

	got := runSensingCase(t, f, d.ID, "after-feedback", "bank_change_request")
	if got.Condition != model.CaseWaitingForPerson {
		t.Fatalf("judgment case stopped waiting after feedback: %s", got.Condition)
	}
	raw, err := f.Store.Get("domain", d.ID)
	if err != nil || raw == nil {
		t.Fatalf("reload domain: %v", err)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded model.Domain
	if err := json.Unmarshal(encoded, &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.GovernanceMode != beforeMode {
		t.Fatalf("governance_mode changed to %s", reloaded.GovernanceMode)
	}
	afterAuth, _ := json.Marshal(reloaded.Authorities)
	afterActions, _ := json.Marshal(reloaded.AllowedActions)
	if string(afterAuth) != string(beforeAuth) || string(afterActions) != string(beforeActions) {
		t.Fatalf("feedback changed authorities or actions")
	}
}

func runSensingCase(t *testing.T, f *engine.Factory, domainID, item, signal string) model.Case {
	t.Helper()
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: domainID, ItemID: item, AutoAdvance: &auto, Unattended: true,
		Evidence: []engine.InlineEvidence{
			{Name: "record", Status: model.EvidencePresent, Value: map[string]any{"id": item, "signal": signal}, Source: "ops", Sensitivity: model.SensitivityInternal},
			{Name: "signal", Status: model.EvidencePresent, Value: signal, Source: "ops", Sensitivity: model.SensitivityInternal},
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
	return got
}

func consentIDs(preview map[string]any) []string {
	switch t := preview["changed_settled_decisions"].(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, strings.TrimSpace(strings.Trim(strings.ReplaceAll(strings.TrimSpace(toString(item)), " ", ""), "")))
			out[len(out)-1] = toString(item)
		}
		return out
	default:
		return nil
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	if s, ok := v.(string); ok {
		return s
	}
	return string(b)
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
