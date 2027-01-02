// Package domaintest validates a declarative domain folder for CI.
package domaintest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"gopkg.in/yaml.v3"
)

// Thresholds are the minimum scores a pack must meet.
type Thresholds struct {
	MinExactMatch float64 `json:"min_exact_match" yaml:"min_exact_match"`
	MinCheckPass  float64 `json:"min_check_pass" yaml:"min_check_pass"`
}

// set replaces the thresholds that are given. Zero means "not given".
func (t *Thresholds) set(exactMatch, checkPass float64) {
	if exactMatch > 0 {
		t.MinExactMatch = exactMatch
	}
	if checkPass > 0 {
		t.MinCheckPass = checkPass
	}
}

// Report is the domain test result.
type Report struct {
	Dir            string         `json:"dir"`
	DomainID       string         `json:"domain_id"`
	OK             bool           `json:"ok"`
	Checks         []string       `json:"checks"`
	Failures       []string       `json:"failures,omitempty"`
	ExactMatchRate float64        `json:"exact_match_rate,omitempty"`
	CheckPassRate  float64        `json:"check_pass_rate,omitempty"`
	EvalCases      int            `json:"eval_cases,omitempty"`
	Thresholds     Thresholds     `json:"thresholds"`
	Scorecard      map[string]any `json:"scorecard,omitempty"`
}

// Options control a domain test run.
type Options struct {
	MinExactMatch float64
	MinCheckPass  float64
	RequireEval   bool
}

// Run validates manifest, SKILL.md, schema examples, offline_rules coverage,
// and optional eval-cases.jsonl accuracy inside an ephemeral database.
func Run(dir string, opts Options) (Report, error) {
	report := Report{Dir: dir, OK: true, Thresholds: Thresholds{MinExactMatch: 0.8, MinCheckPass: 0.8}}
	if file, err := readThresholds(dir); err == nil {
		report.Thresholds.set(file.MinExactMatch, file.MinCheckPass)
	}
	// The caller's thresholds come last, so a pack cannot lower them.
	report.Thresholds.set(opts.MinExactMatch, opts.MinCheckPass)
	loaded, err := domains.Load(dir)
	if err != nil {
		return fail(report, "manifest", err)
	}
	report.DomainID = loaded.ID
	report.Checks = append(report.Checks, "manifest")
	if strings.TrimSpace(loaded.Skill) == "" {
		return fail(report, "skill", fmt.Errorf("SKILL.md is empty"))
	}
	report.Checks = append(report.Checks, "skill")
	if err := validateSchemaExamples(loaded); err != nil {
		return fail(report, "schema", err)
	}
	report.Checks = append(report.Checks, "schema")
	if err := validateOfflineCoverage(loaded); err != nil {
		return fail(report, "offline_rules", err)
	}
	report.Checks = append(report.Checks, "offline_rules")
	casesPath := filepath.Join(dir, "eval-cases.jsonl")
	if _, err := os.Stat(casesPath); err != nil {
		if opts.RequireEval {
			return fail(report, "eval", fmt.Errorf("eval-cases.jsonl is required"))
		}
		report.Checks = append(report.Checks, "eval_skipped")
		return report, nil
	}
	cases, err := engine.LoadLabeledCases(casesPath)
	if err != nil {
		return fail(report, "eval", err)
	}
	dbDir, err := os.MkdirTemp("", "af-domain-test-*")
	if err != nil {
		return fail(report, "eval", err)
	}
	defer os.RemoveAll(dbDir)
	f, err := engine.Open(filepath.Join(dbDir, "test.db"), providers.NewOffline(), nil)
	if err != nil {
		return fail(report, "eval", err)
	}
	defer f.Close()
	people := []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "policy"}}}
	for role := range loaded.Authorities {
		people = append(people, model.Person{ID: role + "-1", Name: role, Authorities: []string{role, "owner"}})
	}
	d, _, err := f.LoadDomain(dir, people)
	if err != nil {
		return fail(report, "eval", err)
	}
	run, err := f.EvaluateLabeledCases(d.ID, "", casesPath, "offline", cases)
	if err != nil {
		return fail(report, "eval", err)
	}
	report.Scorecard = run.Scorecard
	report.EvalCases = len(cases)
	report.ExactMatchRate = asFloat(run.Scorecard["exact_match_rate"])
	report.CheckPassRate = asFloat(run.Scorecard["check_pass_rate"])
	report.Checks = append(report.Checks, "eval")
	if report.ExactMatchRate+1e-9 < report.Thresholds.MinExactMatch {
		return fail(report, "eval", fmt.Errorf("exact_match_rate %.3f is below threshold %.3f", report.ExactMatchRate, report.Thresholds.MinExactMatch))
	}
	if report.CheckPassRate+1e-9 < report.Thresholds.MinCheckPass {
		return fail(report, "eval", fmt.Errorf("check_pass_rate %.3f is below threshold %.3f", report.CheckPassRate, report.Thresholds.MinCheckPass))
	}
	return report, nil
}

func fail(report Report, check string, err error) (Report, error) {
	report.OK = false
	report.Failures = append(report.Failures, check+": "+err.Error())
	return report, err
}

func validateSchemaExamples(d *domains.Domain) error {
	if d.Schema == nil {
		return fmt.Errorf("schema.json is required")
	}
	if err := domains.ValidateRecord(d, map[string]any{}); err != nil && !strings.Contains(err.Error(), "record failed schema") {
		return err
	}
	required := stringSlice(d.Schema["required"])
	for i, example := range d.Examples {
		if !hasRequired(example, required) {
			continue
		}
		if err := domains.ValidateRecord(d, example); err != nil {
			return fmt.Errorf("example %d: %w", i, err)
		}
	}
	return nil
}

func validateOfflineCoverage(d *domains.Domain) error {
	if len(d.OfflineRules) == 0 && len(d.AnswerFields) == 0 {
		return fmt.Errorf("offline_rules are required")
	}
	if len(d.AnswerFields) > 0 {
		return nil
	}
	allowed := map[string]bool{}
	for _, answer := range d.AllowedAnswers {
		allowed[answer] = true
	}
	covered := map[string]bool{}
	hasDefault := false
	for i, rule := range d.OfflineRules {
		answer := strings.TrimSpace(fmt.Sprint(rule["answer"]))
		if answer == "" || answer == "<nil>" {
			return fmt.Errorf("offline rule %d is missing answer", i)
		}
		if len(allowed) > 0 && !allowed[answer] {
			return fmt.Errorf("offline rule %d answer %q is not in allowed_answers", i, answer)
		}
		covered[answer] = true
		if fmt.Sprint(rule["when"]) == "default" {
			hasDefault = true
		}
	}
	if !hasDefault {
		return fmt.Errorf("offline_rules need a default rule")
	}
	return nil
}

func readThresholds(dir string) (Thresholds, error) {
	for _, name := range []string{"test.yaml", "test.yml", "test.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var out Thresholds
		if strings.HasSuffix(name, ".json") {
			if err := yaml.Unmarshal(raw, &out); err != nil {
				return out, err
			}
		} else if err := yaml.Unmarshal(raw, &out); err != nil {
			return out, err
		}
		return out, nil
	}
	return Thresholds{}, os.ErrNotExist
}

func hasRequired(record map[string]any, required []string) bool {
	if len(required) == 0 {
		return len(record) > 0
	}
	for _, key := range required {
		if _, ok := record[key]; !ok {
			return false
		}
	}
	return true
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func asFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	default:
		return 0
	}
}
