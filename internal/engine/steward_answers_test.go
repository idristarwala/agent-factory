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
	practice, heldOut := sidesOf(t, f, build.DomainID)
	inUse := map[string]any{}
	for _, item := range append(practice, heldOut...) {
		inUse[item.ID] = item.Expected
	}
	// Two of the wrong answers are held back. The agents answer all five held-back
	// cases well, but they may not correct the test that grades them.
	if len(build.AnswerChecks) != 3 || build.Single.Total != 5 || build.Single.Correct != 3 || build.GoalMet == nil || *build.GoalMet || build.AsGiven != nil {
		t.Fatalf("%s: %+v", build.Reason, build.AnswerChecks)
	}
	suspected := 0
	for _, check := range build.AnswerChecks {
		if inUse[check.CaseID] != check.Answer {
			t.Fatalf("the design uses %v: %+v", inUse[check.CaseID], check)
		}
		if check.HeldOut {
			suspected++
			if check.Status != model.AnswerSuspected || check.Answer != check.Recorded || check.Suggested == check.Recorded || check.Reason == "" || check.DecidedBy != "" {
				t.Fatalf("%+v", check)
			}
			continue
		}
		if check.Status != model.AnswerCorrected || check.Answer == check.Recorded || check.Reason == "" || check.DecidedBy == "" {
			t.Fatalf("%+v", check)
		}
	}
	if suspected != 2 || !strings.Contains(build.Reason, "still count as given: 2") {
		t.Fatalf("%d suspected: %s", suspected, build.Reason)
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
	// Until then a practice case neither teaches nor scores, and a held-back one
	// counts as given: leaving it out would also change the test.
	if build.Single.Total != build.HeldOutCases || build.Single.Correct != 3 {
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
				want := any(nil)
				if check.HeldOut {
					want = check.Recorded
				}
				if check.Status != tt.status || check.Answer != want {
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

// sidesOf reads which past cases a build practiced on and which it held back.
func sidesOf(t *testing.T, f *engine.Factory, domainID string) (practice, heldOut []engine.LabeledCase) {
	t.Helper()
	var design struct {
		Practice []engine.LabeledCase `json:"practice"`
		HeldOut  []engine.LabeledCase `json:"held_out"`
	}
	raw, err := f.Store.Get("swarm_design", domainID)
	if err == nil {
		var doc []byte
		if doc, err = json.Marshal(raw); err == nil {
			err = json.Unmarshal(doc, &design)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return design.Practice, design.HeldOut
}

func swapped(answer any) any { return map[any]any{"small": "big", "big": "small"}[answer] }

// relabel swaps the answers of some cases.
func relabel(cases []engine.LabeledCase, wrong []engine.LabeledCase) []engine.LabeledCase {
	ids := map[string]bool{}
	for _, item := range wrong {
		ids[item.ID] = true
	}
	out := append([]engine.LabeledCase{}, cases...)
	for i := range out {
		if ids[out[i].ID] {
			out[i].Expected = swapped(out[i].Expected)
		}
	}
	return out
}

func TestCorrectionsAreTakenBackWhenMostAnswersLookWrong(t *testing.T) {
	for _, governance := range []string{model.GovernanceAutonomous, model.GovernanceHumanGoverned} {
		t.Run(governance, func(t *testing.T) {
			m := &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50, check: sizeCheck}
			f := stewardFactory(t, m)
			in := engine.BuildSwarmInput{Goal: "Sort parcels", Cases: fewParcels(t), MaxRounds: 1, Governance: governance}
			clean, err := f.BuildSwarm(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			// Under half of the practice answers are wrong, and every held-back one.
			practice, heldOut := sidesOf(t, f, clean.DomainID)
			wrong := append(append([]engine.LabeledCase{}, practice[:len(practice)/2]...), heldOut...)
			in.Cases = relabel(in.Cases, wrong)
			build, err := f.BuildSwarm(context.Background(), in)
			if err != nil || build.Status != model.SwarmBuildReady {
				t.Fatalf("%s: %s, err %v", build.Status, build.Reason, err)
			}
			if !strings.Contains(build.Reason, "used as given") || strings.Contains(build.Reason, "corrected") || strings.Contains(build.Reason, "has to settle") || len(build.AnswerChecks) != 0 || build.AsGiven != nil {
				t.Fatalf("%s: %+v", build.Reason, build.AnswerChecks)
			}
			given := map[string]any{}
			for _, item := range in.Cases {
				given[item.ID] = item.Expected
			}
			practice, heldOut = sidesOf(t, f, build.DomainID)
			for _, item := range append(practice, heldOut...) {
				if item.Expected != given[item.ID] {
					t.Fatalf("case %s keeps a correction that was taken back", item.ID)
				}
			}
		})
	}
}

func TestNoDesignIsAdoptedWithoutAComparison(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: fewParcels(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, before := sidesOf(t, f, build.DomainID)
	// The current design now does badly on practice, and the new one does well.
	m.soloLimit, m.teamLimit = 90, 90
	m.designs = []string{strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)}
	first, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil || first.Previous == nil || first.Previous.Total != len(before) {
		t.Fatalf("%s: %+v err %v", first.Reason, first.Previous, err)
	}
	practice, heldOut := sidesOf(t, f, build.DomainID)
	if len(heldOut) != 0 || len(practice) != build.PracticeCases+build.HeldOutCases {
		t.Fatalf("%d cases are still held back, %d practice", len(heldOut), len(practice))
	}
	now, _ := findDomain(f, build.DomainID)
	// The held-back cases chose that design, so they cannot choose another.
	again, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil || !strings.Contains(again.Reason, "unchanged: the earlier held-back cases already decided an improvement") || again.Single != nil || again.TotalTokens != 0 {
		t.Fatalf("%s err %v", again.Reason, err)
	}
	if after, _ := findDomain(f, build.DomainID); after.CurrentConfigurationID != now.CurrentConfigurationID {
		t.Fatal("a design was adopted without a comparison")
	}
}

func TestASettledAnswerFromAnotherRunIsKept(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 90, check: sizeCheck}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	practice, _ := sidesOf(t, f, build.DomainID)
	settled := model.AnswerCheck{CaseID: practice[0].ID, Recorded: practice[0].Expected, Suggested: swapped(practice[0].Expected), Answer: practice[0].Expected, Status: model.AnswerSettled, DecidedBy: "ana"}
	// While this run designs, another one questions an answer and a person settles it.
	m.designs = []string{strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)}
	m.whileDesigning = func() {
		raw, err := f.Store.Get("swarm_design", build.DomainID)
		if err == nil {
			raw["checks"] = []model.AnswerCheck{settled}
			err = f.Store.Put("swarm_design", build.DomainID, raw)
		}
		if err != nil {
			t.Error(err)
		}
	}
	improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil || strings.Contains(improved.Reason, "unchanged") {
		t.Fatalf("%s err %v", improved.Reason, err)
	}
	checks, err := f.PastAnswers(build.DomainID)
	if err != nil || len(checks) != 1 || checks[0].DecidedBy != "ana" || len(improved.AnswerChecks) != 1 {
		t.Fatalf("%+v, in the record %+v, err %v", checks, improved.AnswerChecks, err)
	}
}
