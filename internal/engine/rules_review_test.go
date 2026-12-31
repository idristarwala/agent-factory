package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func decision(approve bool, reason string, replaces ...string) func(string) string {
	quoted := []string{}
	for _, id := range replaces {
		quoted = append(quoted, fmt.Sprintf("%q", id))
	}
	return func(string) string {
		return fmt.Sprintf(`{"approve":%v,"reason":%q,"replaces":[%s]}`, approve, reason, strings.Join(quoted, ","))
	}
}

func discovered(statement, affects string) string {
	return fmt.Sprintf(`{"rules":[{"statement":%q,"about":"answers","affects":%q,"finding_id":"","conflicts_with":[]}]}`, statement, affects)
}

func settleMore(t *testing.T, f *engine.Factory, from int) {
	t.Helper()
	for size := from; size < from+10; size++ {
		if _, err := f.Decide(answer(t, f, float64(size)).ProposalID, "ana", "accept", "right", ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnAgentReviewsRulesWhereAgentsDecide(t *testing.T) {
	for name, tc := range map[string]struct {
		found   string
		review  func(string) string
		state   string
		why     string
		reviews int
	}{
		"approved":            {discovered("Parcels are big from 50 up.", "money"), decision(true, "It follows the goal."), model.RuleOn, "", 1},
		"refused":             {discovered("Parcels are big from 50 up.", "customers"), decision(false, "It favors one customer."), model.RulePaused, "It favors one customer.", 1},
		"no answer":           {discovered("Parcels are big from 50 up.", "money"), func(string) string { return `{"approve":true}` }, model.RuleWaiting, "money", 1},
		"harmless needs none": {discovered("Parcels are big from 50 up.", "none"), nil, model.RuleOn, "", 0},
		"tests decide first":  {discovered("Parcels are big from 2000 up.", "money"), nil, model.RuleTesting, "settled cases", 0},
	} {
		t.Run(name, func(t *testing.T) {
			m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: tc.found, review: tc.review, governance: model.GovernanceAutonomous}
			f := ruleFactory(t, m)
			learn(t, f)
			rule := onlyRule(t, f)
			if rule.State != tc.state || !strings.Contains(rule.Why, tc.why) || len(m.ruleReviews) != tc.reviews {
				t.Fatalf("%d reviews, rule %+v review %+v", len(m.ruleReviews), rule, rule.Review)
			}
			if decided := rule.State == model.RuleOn || rule.State == model.RulePaused; decided && tc.reviews > 0 && (rule.Review == nil || rule.Review.Reason == "" || rule.Review.By == "") {
				t.Fatalf("review %+v", rule.Review)
			}
			if tc.reviews > 0 && (!strings.Contains(m.ruleReviews[0], "it affects") || !strings.Contains(m.ruleReviews[0], "cases_compared")) {
				t.Fatalf("the reviewer was shown %s", m.ruleReviews[0])
			}
			if notes, err := f.Store.List("owner_notification", 0, 0); err != nil || strings.Contains(fmt.Sprint(notes), "waits for your approval") {
				t.Fatalf("a person was asked: %v %v", notes, err)
			}
			if tc.state == model.RulePaused {
				// A person has the last word.
				if on, err := f.ApproveRule(rule.ID, "ana", ""); err != nil || on.State != model.RuleOn {
					t.Fatalf("%+v err %v", on, err)
				}
			}
		})
	}
}

func TestTheReviewerSettlesAConflict(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}, governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m, "Parcels are big from 60 up.")
	old := onlyRule(t, f)
	m.readings, m.review = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}, decision(true, "The person corrected the older rule.", old.ID)
	correct(t, f, "carl", answer(t, f, 54).CaseID, "50 and over is big now.", "big")
	learn(t, f)
	states := map[string]string{}
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		states[rule.Statement] = rule.State
	}
	if states["Parcels are big from 50 up."] != model.RuleOn || states[old.Statement] != model.RulePaused {
		t.Fatalf("%v", states)
	}
	if got := answer(t, f, 56); got.Answer != "big" {
		t.Fatal("the rule the reviewer chose does not govern")
	}
	if conflicts, err := f.Store.List("conflict", 0, 0); err != nil || len(conflicts) != 0 {
		t.Fatalf("a person was asked to choose: %v %v", conflicts, err)
	}
}

func TestAgentsKeepWhatAPersonConfirmed(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}, governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m, "Parcels are big from 60 up.")
	old := onlyRule(t, f)
	if _, err := f.PauseRule(old.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ApproveRule(old.ID, "ana", "this is our policy"); err != nil {
		t.Fatal(err)
	}
	m.readings, m.review = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}, decision(true, "Newer is better.", old.ID)
	correct(t, f, "carl", answer(t, f, 54).CaseID, "50 and over is big now.", "big")
	learn(t, f)
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		if (rule.ID == old.ID) != (rule.State == model.RuleOn) {
			t.Fatalf("%+v", rule)
		}
	}
	// It makes results worse, but the person said why it has to stay.
	settleMore(t, f, 101)
	learn(t, f)
	if d, _ := findDomain(f, "parcels"); d.ID == "" {
		t.Fatal("no domain")
	}
	if rules, _ = f.ListRules("parcels"); rules[len(rules)-1].State != model.RuleOn {
		t.Fatalf("agents switched off a confirmed rule: %+v", rules[len(rules)-1])
	}
}

func TestAgentsSwitchOffAHarmfulSuppliedRule(t *testing.T) {
	m := &swarmModel{soloLimit: 50, teamLimit: 50, readings: []string{reading("x", "answers", "none")}, governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m)
	if _, err := f.SupplyRule(context.Background(), "parcels", "ana", "Parcels are big from 1 up."); err != nil {
		t.Fatal(err)
	}
	report := learn(t, f)
	if len(report.Paused) != 1 || onlyRule(t, f).State != model.RulePaused {
		t.Fatalf("%+v", report)
	}
}
