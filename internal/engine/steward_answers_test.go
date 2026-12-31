package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

var optionPattern = regexp.MustCompile(`\\*"option_1\\*":\\*"(big|small)\\*",\\*"option_2\\*":\\*"(big|small)\\*"`)

// sizeCheck judges an answer by the case's size, as a careful checker would.
func sizeCheck(raw string) string {
	size, options := 0.0, optionPattern.FindStringSubmatch(raw)
	if match := regexp.MustCompile(`\\*"size\\*":([0-9]+)`).FindStringSubmatch(raw); match != nil {
		_, _ = fmt.Sscan(match[1], &size)
	}
	right, fits := "small", "option_1"
	if size >= 50 {
		right = "big"
	}
	if options == nil {
		return `{"verdicts":[]}`
	}
	if options[2] == right {
		fits = "option_2"
	}
	return fmt.Sprintf(`{"verdicts":[{"field":"answer","reason":"The size is %v.","fits":%q}]}`, size, fits)
}

// mislabeled gives one practice case and one held-back case the wrong answer.
func mislabeled(t *testing.T) []engine.LabeledCase {
	t.Helper()
	cases := fewParcels(t)
	for i := range cases {
		if size := cases[i].Input["size"]; size == 3.0 || size == 45.0 || size == 93.0 {
			cases[i].Expected = map[any]any{"small": "big", "big": "small"}[cases[i].Expected]
		}
	}
	return cases
}

func buildMislabeled(t *testing.T, m *swarmModel, governance string) (*engine.Factory, model.SwarmBuild) {
	t.Helper()
	m.designs, m.soloLimit, m.teamLimit = []string{goodDesign}, 50, 50
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: mislabeled(t), MaxRounds: 1, Governance: governance})
	if err != nil || build.Status != model.SwarmBuildReady {
		t.Fatalf("%s: %s, err %v", build.Status, build.Reason, err)
	}
	return f, build
}

func TestAgentsCorrectPastAnswersTheEvidenceContradicts(t *testing.T) {
	m := &swarmModel{check: sizeCheck}
	f, build := buildMislabeled(t, m, "")
	if len(build.AnswerChecks) != 3 || build.Single.Correct != build.Single.Total {
		t.Fatalf("%s: %+v", build.Reason, build.AnswerChecks)
	}
	for _, check := range build.AnswerChecks {
		if check.Status != model.AnswerCorrected || check.Answer == check.Recorded || check.Reason == "" || check.DecidedBy == "" {
			t.Fatalf("%+v", check)
		}
	}
	if build.AsGiven == nil || build.AsGiven.Total != build.Single.Total || build.AsGiven.Correct >= build.Single.Correct {
		t.Fatalf("as given %+v, now %+v", build.AsGiven, build.Single)
	}
	d, _ := findDomain(f, build.DomainID)
	if d.GovernanceMode != model.GovernanceAutonomous {
		t.Fatalf("governance %q", d.GovernanceMode)
	}
	// The checker is not told which answer was the past one.
	for _, raw := range m.checks {
		for _, word := range []string{"recorded", "suggested", "past answer"} {
			if strings.Contains(raw, word) {
				t.Fatalf("the check says %q: %s", word, raw)
			}
		}
	}

	// A person can put the old answer back, and it then stays.
	first := build.AnswerChecks[0]
	settled, err := f.SettlePastAnswer(build.DomainID, first.CaseID, "local", "restore", nil)
	if err != nil || settled.Status != model.AnswerSettled || settled.Answer != first.Recorded {
		t.Fatalf("%+v err %v", settled, err)
	}
	if _, err := f.SettlePastAnswer(build.DomainID, first.CaseID, "local", "set", "huge"); err == nil {
		t.Fatal("an answer nobody ever gave was accepted")
	}
	before := len(m.checks)
	if _, err := f.ImproveSwarm(context.Background(), build.DomainID, "local"); err != nil {
		t.Fatal(err)
	}
	checks, err := f.PastAnswers(build.DomainID)
	if err != nil || len(checks) != 3 || checks[0].Answer != first.Recorded || checks[0].Status != model.AnswerSettled || len(m.checks) != before {
		t.Fatalf("%+v, %d new checks, err %v", checks, len(m.checks)-before, err)
	}
}

func TestAPersonSettlesPastAnswersWhenApprovalIsAsked(t *testing.T) {
	f, build := buildMislabeled(t, &swarmModel{check: sizeCheck}, model.GovernanceHumanGoverned)
	if len(build.AnswerChecks) != 3 || !strings.Contains(build.Reason, "a person has to settle: 3") {
		t.Fatalf("%s: %+v", build.Reason, build.AnswerChecks)
	}
	// Until then the case neither teaches nor scores.
	if build.Single.Total >= build.HeldOutCases {
		t.Fatalf("scored %d of %d", build.Single.Total, build.HeldOutCases)
	}
	check := build.AnswerChecks[0]
	if check.Status != model.AnswerWaiting || check.Answer != nil {
		t.Fatalf("%+v", check)
	}
	settled, err := f.SettlePastAnswer(build.DomainID, check.CaseID, "local", "accept", nil)
	if err != nil || settled.Answer != check.Suggested || settled.DecidedBy != "local" {
		t.Fatalf("%+v err %v", settled, err)
	}
}

func TestPastAnswersStandUnlessTheChecksRuleThemOut(t *testing.T) {
	for name, tt := range map[string]struct {
		check  func(string) string
		status string
	}{
		"unclear": {func(string) string { return `{"verdicts":[{"field":"answer","reason":"No size.","fits":"unclear"}]}` }, ""},
		// The first option wins whatever it says, so the two checks disagree or the past answer wins the first.
		"always the first": {func(string) string {
			return `{"verdicts":[{"field":"answer","reason":"It is first.","fits":"option_1"}]}`
		}, model.AnswerUnsettled},
		"no reason": {func(string) string { return `{"verdicts":[{"field":"answer","reason":"","fits":"option_1"}]}` }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, build := buildMislabeled(t, &swarmModel{check: tt.check}, "")
			if (tt.status == "") != (len(build.AnswerChecks) == 0) {
				t.Fatalf("%+v", build.AnswerChecks)
			}
			for _, check := range build.AnswerChecks {
				if check.Status != tt.status || check.Answer != nil {
					t.Fatalf("%+v", check)
				}
			}
		})
	}
}

func TestManyWrongPastAnswersAreUsedAsGiven(t *testing.T) {
	cases := fewParcels(t)
	for i := range cases {
		cases[i].Expected = map[any]any{"small": "big", "big": "small"}[cases[i].Expected]
	}
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50, check: sizeCheck}
	build, err := stewardFactory(t, m).BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: cases, MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(build.AnswerChecks) != 0 || build.Single.Correct != 0 || !strings.Contains(build.Reason, "used as given") {
		raw, _ := json.Marshal(build)
		t.Fatalf("%s", raw)
	}
}
