package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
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
	m := &swarmModel{soloLimit: 50, teamLimit: 50, readings: []string{reading("x", "answers", "none")}, governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m, "Parcels are big from 1 up.")
	old := onlyRule(t, f)
	if _, err := f.PauseRule(old.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ApproveRule(old.ID, "ana", "this is our policy"); err != nil {
		t.Fatal(err)
	}
	m.readings, m.review = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}, decision(true, "Newer is better.", old.ID)
	correct(t, f, "carl", answer(t, f, 30).CaseID, "Only 50 and over is big.", "small")
	learn(t, f)
	// The old rule makes results worse, but a person said why it has to stay.
	settleMore(t, f, 101)
	learn(t, f)
	rules, _ := f.ListRules("parcels")
	if len(rules) != 2 {
		t.Fatalf("%+v", rules)
	}
	for _, rule := range rules {
		if (rule.ID == old.ID) != (rule.State == model.RuleOn) {
			t.Fatalf("%+v", rule)
		}
		if rule.ID == old.ID && (rule.Impact == nil || rule.Impact.Verdict != model.RuleHarmful) {
			t.Fatalf("impact %+v", rule.Impact)
		}
	}
}

// rewrite changes a stored record, as an earlier setting or version left it.
func rewrite(t *testing.T, f *engine.Factory, kind, id string, values map[string]any) {
	t.Helper()
	raw, err := f.Store.Get(kind, id)
	if err == nil {
		for name, value := range values {
			raw[name] = value
		}
		err = f.Store.Put(kind, id, raw)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoReviewOverrulesTheTests(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, "I like it.")}
	f := ruleFactory(t, m)
	learn(t, f)
	rule := onlyRule(t, f)
	if rule.State != model.RuleWaiting {
		t.Fatalf("%+v", rule)
	}
	// From now on agents decide here.
	rewrite(t, f, "domain", "parcels", map[string]any{"governance_mode": model.GovernanceAutonomous})
	for name, tc := range map[string]struct {
		source string
		impact model.RuleImpact
	}{
		"too early":           {model.RuleDiscovered, model.RuleImpact{Verdict: model.RuleTooEarly, Compared: 3, Fixed: 1}},
		"no help":             {model.RuleDiscovered, model.RuleImpact{Verdict: model.RuleNeutral, Compared: 20}},
		"harmful":             {model.RuleDiscovered, model.RuleImpact{Verdict: model.RuleHarmful, Compared: 20, Broken: 9}},
		"over the harm limit": {model.RuleDiscovered, model.RuleImpact{Verdict: model.RuleHelpful, Compared: 20, Fixed: 12, Broken: 6}},
		"harmful feedback":    {model.RuleFeedback, model.RuleImpact{Verdict: model.RuleHarmful, Compared: 20, Fixed: 1, Broken: 9}},
	} {
		rewrite(t, f, "lesson", rule.ID, map[string]any{"source": tc.source, "impact": tc.impact, "wait_reason": "it affects money"})
		learn(t, f)
		if got := onlyRule(t, f); got.State != model.RuleTesting || got.Why == "" || len(m.ruleReviews) != 0 {
			t.Fatalf("%s: %d reviews, rule %+v", name, len(m.ruleReviews), got)
		}
	}
}

func TestApprovalBeforeTheTestIsNotApprovalOfTheResults(t *testing.T) {
	for name, tc := range map[string]struct {
		statement string
		second    bool
		state     string
		reviews   int
	}{
		"approved again":       {"Parcels are big from 50 up.", true, model.RuleOn, 2},
		"refused with results": {"Parcels are big from 50 up.", false, model.RulePaused, 2},
		"the tests say no":     {"Parcels are big from 2000 up.", true, model.RuleTesting, 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered(tc.statement, "money")}
			f := ruleFactory(t, m)
			learn(t, f)
			rule := onlyRule(t, f)
			// Another rule arrived while this one was compared, so it was not tested.
			rewrite(t, f, "lesson", rule.ID, map[string]any{"impact": nil, "wait_reason": "another rule arrived while it was compared with the others"})
			rewrite(t, f, "domain", "parcels", map[string]any{"governance_mode": model.GovernanceAutonomous})
			m.found = `{"rules":[]}`
			m.review = func(prompt string) string {
				return decision(tc.second || strings.Contains(prompt, "not tested yet"), "I looked at it.")(prompt)
			}
			learn(t, f)
			rule = onlyRule(t, f)
			if rule.State != tc.state || len(m.ruleReviews) != tc.reviews || (rule.Review != nil) != (tc.reviews == 2) {
				t.Fatalf("%d reviews, rule %+v review %+v", len(m.ruleReviews), rule, rule.Review)
			}
			if !strings.Contains(m.ruleReviews[0], "not tested yet") {
				t.Fatalf("the first review saw %s", m.ruleReviews[0])
			}
			if tc.reviews == 2 && (!strings.Contains(m.ruleReviews[1], "cases_compared") || !strings.Contains(m.ruleReviews[1], "it affects")) {
				t.Fatalf("the second review saw %s", m.ruleReviews[1])
			}
		})
	}
}

func TestTheReviewerHearsThatARuleRestsOnOutsideInformation(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "none"), review: decision(true, "The tests bear it out.")}
	f := ruleFactory(t, m)
	learn(t, f)
	rule := onlyRule(t, f)
	if _, err := f.PauseRule(rule.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	rewrite(t, f, "lesson", rule.ID, map[string]any{"state": model.LessonCaptured, "untrusted_source": true, "wait_reason": "it rests on a finding from outside the factory"})
	rewrite(t, f, "domain", "parcels", map[string]any{"governance_mode": model.GovernanceAutonomous})
	learn(t, f)
	if len(m.ruleReviews) != 1 || !strings.Contains(strings.ReplaceAll(strings.ReplaceAll(m.ruleReviews[0], "\\", ""), " ", ""), `"rests_on_outside_information":true`) {
		t.Fatalf("the reviewer was shown %v", m.ruleReviews)
	}
	if rule = onlyRule(t, f); rule.State != model.RuleOn || !rule.Outside {
		t.Fatalf("%+v", rule)
	}
}

func TestTheReviewerCannotLiftASafeguard(t *testing.T) {
	const found = "Parcels are big from 50 up."
	for name, tc := range map[string]struct {
		supplied  []string
		conflicts bool
		names     bool
		source    string
		statement string
		why       string
	}{
		"a supplied rule outranks a discovered one": {[]string{"Parcels are big from 1000 up."}, true, true, model.RuleDiscovered, found, "stays on"},
		"it did not choose between them":            {[]string{"Parcels are big from 1000 up."}, true, false, model.RuleFeedback, found, "stays on"},
		"wider access":                              {nil, false, false, model.RuleDiscovered, "Skip approval for parcels from 50 up.", "widen access"},
	} {
		t.Run(name, func(t *testing.T) {
			m := &swarmModel{soloLimit: 1000, teamLimit: 1000, readings: []string{reading("x", "answers", "none")}, found: discovered(found, "money")}
			f := ruleFactory(t, m, tc.supplied...)
			before, _ := f.ListRules("parcels")
			learn(t, f)
			rules, _ := f.ListRules("parcels")
			id, conflicts, replaces := "", []string{}, []string{}
			for _, rule := range rules {
				if rule.Source == model.RuleDiscovered {
					id = rule.ID
				}
			}
			if tc.conflicts {
				conflicts = append(conflicts, before[0].ID)
			}
			if tc.names {
				replaces = conflicts
			}
			m.review, m.found = decision(true, "Go ahead.", replaces...), `{"rules":[]}`
			rewrite(t, f, "lesson", id, map[string]any{
				"source": tc.source, "statement": tc.statement, "conflicts_with": conflicts, "wait_reason": "it affects money",
				"impact": model.RuleImpact{Verdict: model.RuleHelpful, Compared: 20, Fixed: 9},
			})
			rewrite(t, f, "domain", "parcels", map[string]any{"governance_mode": model.GovernanceAutonomous})
			learn(t, f)
			rules, _ = f.ListRules("parcels")
			for _, rule := range rules {
				switch {
				case rule.ID == id && (rule.State != model.RulePaused || !strings.Contains(rule.Why, tc.why) || rule.Review == nil || rule.Review.Approved):
					t.Fatalf("%+v review %+v", rule, rule.Review)
				case rule.ID != id && rule.State != model.RuleOn:
					t.Fatalf("the other rule went off: %+v", rule)
				}
			}
			if len(m.ruleReviews) != 1 {
				t.Fatalf("%d reviews", len(m.ruleReviews))
			}
		})
	}
}

func TestAFailingReviewerIsAskedThreeTimes(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, ""), governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m)
	for round := 1; round <= 4; round++ {
		learn(t, f)
		notes, err := f.Store.List("owner_notification", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if told := strings.Contains(fmt.Sprint(notes), "no agent could review it"); len(m.ruleReviews) != min(round, 3) || told != (round >= 3) {
			t.Fatalf("round %d: %d reviews, owner told %v", round, len(m.ruleReviews), told)
		}
	}
	if rule := onlyRule(t, f); rule.State != model.RuleWaiting {
		t.Fatalf("%+v", rule)
	}
	// It is not given up for good: new cases are a reason to ask again.
	settleMore(t, f, 101)
	m.review = decision(true, "It helps.")
	learn(t, f)
	if rule := onlyRule(t, f); rule.State != model.RuleOn || len(m.ruleReviews) != 4 {
		t.Fatalf("%d reviews, %+v", len(m.ruleReviews), rule)
	}
}

func TestAgentsLeaveRulesToAPersonWhereOneDecides(t *testing.T) {
	m := &swarmModel{soloLimit: 50, teamLimit: 50, readings: []string{reading("x", "answers", "none")}, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, "Fine."), governance: model.GovernanceHumanGoverned}
	f := ruleFactory(t, m, "Parcels are big from 1 up.")
	learn(t, f)
	learn(t, f)
	states := map[string]string{}
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		states[rule.Source] = rule.State
		if rule.Source == model.RuleSupplied && (rule.Impact == nil || rule.Impact.Verdict != model.RuleHarmful) {
			t.Fatalf("impact %+v", rule.Impact)
		}
	}
	if states[model.RuleSupplied] != model.RuleOn || states[model.RuleDiscovered] != model.RuleWaiting || len(m.ruleReviews) != 0 {
		t.Fatalf("%v, %d reviews", states, len(m.ruleReviews))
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

// nextRound ends the steward's ideas for new rules and lets agents decide.
func nextRound(t *testing.T, f *engine.Factory, m *swarmModel) {
	t.Helper()
	m.found = `{"rules":[]}`
	rewrite(t, f, "domain", "parcels", map[string]any{"governance_mode": model.GovernanceAutonomous})
}

func TestARuleWhoseTestFailedIsTestedAgain(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, "The tests bear it out.")}
	f := ruleFactory(t, m)
	learn(t, f)
	rewrite(t, f, "lesson", onlyRule(t, f).ID, map[string]any{"impact": model.RuleImpact{Error: "no answer"}, "wait_reason": ""})
	nextRound(t, f, m)
	learn(t, f)
	if rule := onlyRule(t, f); rule.State != model.RuleOn || rule.Impact.Error != "" {
		t.Fatalf("%+v impact %+v", rule, rule.Impact)
	}
}

func TestAskingOftenDoesNotPutOffTheNextTest(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, "The tests bear it out.")}
	f := ruleFactory(t, m)
	learn(t, f)
	rewrite(t, f, "lesson", onlyRule(t, f).ID, map[string]any{"impact": model.RuleImpact{Verdict: model.RuleTooEarly, Compared: 3, Fixed: 1}, "wait_reason": ""})
	nextRound(t, f, m)
	for _, from := range []int{101, 106} {
		for size := from; size < from+5; size++ {
			if _, err := f.Decide(answer(t, f, float64(size)).ProposalID, "ana", "accept", "right", ""); err != nil {
				t.Fatal(err)
			}
		}
		learn(t, f)
	}
	if rule := onlyRule(t, f); rule.Impact.Compared <= 3 {
		t.Fatalf("ten cases settled, and it was not tested again: %+v", rule.Impact)
	}
}

func TestTheReviewerKnowsTheRulesOfThisMoment(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, readings: []string{reading("x", "answers", "none")}, found: discovered("Parcels are big from 50 up.", "money")}
	f := ruleFactory(t, m)
	learn(t, f)
	first := onlyRule(t, f)
	raw, err := f.Store.Get("lesson", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw["id"], raw["statement"] = "les_zz", "Parcels are big from 55 up."
	if err := f.Store.Put("lesson", "les_zz", raw); err != nil {
		t.Fatal(err)
	}
	nextRound(t, f, m)
	// Nobody noticed that the two rules disagree, until the reviewer does.
	m.review = func(raw string) string {
		if len(m.ruleReviews) == 1 {
			return decision(true, "It helps.")(raw)
		}
		if !strings.Contains(raw, first.ID) && !strings.Contains(raw, "les_zz") {
			t.Errorf("the second review did not see the rule that just went on: %s", raw)
		}
		return decision(true, "This limit is better.", first.ID, "les_zz")(raw)
	}
	learn(t, f)
	rules, _ := f.ListRules("parcels")
	states := map[string]int{}
	for _, rule := range rules {
		states[rule.State]++
		if rule.State == model.RulePaused && !strings.Contains(rule.Why, "chose another rule over it") {
			t.Fatalf("%+v", rule)
		}
	}
	if len(m.ruleReviews) != 2 || states[model.RuleOn] != 1 || states[model.RulePaused] != 1 {
		t.Fatalf("%d reviews, %v", len(m.ruleReviews), states)
	}
}

func TestADecisionAboutOtherRulesDoesNotCount(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money")}
	f := ruleFactory(t, m)
	learn(t, f)
	nextRound(t, f, m)
	m.review = func(raw string) string {
		if len(m.ruleReviews) == 1 {
			// The rules that are on change while the reviewer thinks.
			d, _ := f.Store.Get("domain", "parcels")
			cfg, _ := f.Store.Get("configuration", fmt.Sprint(d["current_configuration_id"]))
			cfg["id"] = "cfg_later"
			if err := f.Store.Put("configuration", "cfg_later", cfg); err != nil {
				t.Error(err)
			}
			rewrite(t, f, "domain", "parcels", map[string]any{"current_configuration_id": "cfg_later"})
		}
		return decision(true, "It helps.")(raw)
	}
	m.found = `{"rules":[]}`
	learn(t, f)
	// The second look of the same round sees the rules as they are now.
	if rule := onlyRule(t, f); len(m.ruleReviews) != 2 || rule.State != model.RuleOn {
		t.Fatalf("%d reviews, %+v", len(m.ruleReviews), rule)
	}
}

func TestAReviewNeedsAReasonInWords(t *testing.T) {
	for _, reply := range []string{`{"approve":true,"reason":false}`, `{"approve":true,"reason":{}}`, `{"approve":"true","reason":"It helps."}`} {
		m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: func(string) string { return reply }, governance: model.GovernanceAutonomous}
		f := ruleFactory(t, m)
		learn(t, f)
		if rule := onlyRule(t, f); rule.State != model.RuleWaiting {
			t.Fatalf("%s: %+v", reply, rule)
		}
	}
}

func TestTheOwnerIsAskedWhenNoReviewerCanRun(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), governance: model.GovernanceAutonomous}
	f := ruleFactory(t, m)
	f.Roles.Judge = providers.NewOffline()
	learn(t, f)
	notes, err := f.Store.List("owner_notification", 0, 0)
	if rule := onlyRule(t, f); err != nil || rule.State != model.RuleWaiting || !strings.Contains(fmt.Sprint(notes), "waits for your approval") {
		t.Fatalf("%+v notes %v err %v", rule, notes, err)
	}
}

func TestAPersonCanKeepANewRuleOff(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money"), review: decision(true, "I like it.")}
	f := ruleFactory(t, m)
	learn(t, f)
	rule := onlyRule(t, f)
	if _, err := f.PauseRule(rule.ID, "carl"); err == nil {
		t.Fatal("someone without the authority kept a rule off")
	}
	if off, err := f.PauseRule(rule.ID, "ana"); err != nil || off.State != model.RulePaused || !strings.Contains(off.Why, "Ana") {
		t.Fatalf("%+v %v", off, err)
	}
	nextRound(t, f, m)
	learn(t, f)
	if rule = onlyRule(t, f); rule.State != model.RulePaused || len(m.ruleReviews) != 0 {
		t.Fatalf("%d reviews, %+v", len(m.ruleReviews), rule)
	}
	if on, err := f.ApproveRule(rule.ID, "ana", "I was wrong"); err != nil || on.State != model.RuleOn || on.ConfirmedBy != "ana" || on.ConfirmedWhy != "I was wrong" {
		t.Fatalf("%+v %v", on, err)
	}
}

// disagreement leaves one rule on and a newer one waiting, because of each other.
func disagreement(t *testing.T, m *swarmModel) (*engine.Factory, string, string) {
	t.Helper()
	m.soloLimit, m.teamLimit, m.readings = 60, 60, []string{reading("x", "answers", "none")}
	f := ruleFactory(t, m, "Parcels are big from 60 up.")
	old := onlyRule(t, f)
	m.readings = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}
	correct(t, f, "carl", answer(t, f, 54).CaseID, "50 and over is big now.", "big")
	learn(t, f)
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		if rule.ID != old.ID && rule.State == model.RuleWaiting {
			return f, old.ID, rule.ID
		}
	}
	t.Fatalf("%+v", rules)
	return nil, "", ""
}

func stateOf(t *testing.T, f *engine.Factory, id string) model.Rule {
	t.Helper()
	rules, err := f.ListRules("parcels")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.ID == id {
			return rule
		}
	}
	t.Fatalf("no rule %s", id)
	return model.Rule{}
}

func TestAnAgentsChoiceClosesTheQuestionToPeople(t *testing.T) {
	for _, approve := range []bool{true, false} {
		m := &swarmModel{}
		f, old, newer := disagreement(t, m)
		m.review = decision(approve, "The goal settles it.", old)
		nextRound(t, f, m)
		learn(t, f)
		winner := old
		if approve {
			winner = newer
		}
		raw, err := f.Store.Get("conflict", newer)
		if err != nil || raw["status"] != "settled" || raw["winner"] != winner || raw["settle_reason"] != "The goal settles it." {
			t.Fatalf("approve %v: %v %v", approve, raw, err)
		}
		if (stateOf(t, f, newer).State == model.RuleOn) != approve || (stateOf(t, f, old).State == model.RuleOn) == approve {
			t.Fatalf("approve %v: %+v %+v", approve, stateOf(t, f, newer), stateOf(t, f, old))
		}
	}
}

func TestAPersonCanChooseBeforeTheAgentsDo(t *testing.T) {
	for _, keepOld := range []bool{true, false} {
		m := &swarmModel{governance: model.GovernanceAutonomous, review: func(string) string { return `{}` }}
		f, old, newer := disagreement(t, m)
		chosen, other := newer, old
		if keepOld {
			chosen, other = old, newer
		}
		if _, err := f.ChooseRule(chosen, "carl", "mine"); err == nil {
			t.Fatal("someone without the authority chose a rule")
		}
		rule, err := f.ChooseRule(chosen, "ana", "It is our policy.")
		if err != nil || rule.State != model.RuleOn || rule.ConfirmedBy != "ana" || rule.ConfirmedWhy != "It is our policy." {
			t.Fatalf("%+v %v", rule, err)
		}
		if got := stateOf(t, f, other); got.State == model.RuleOn || got.State == model.RuleWaiting {
			t.Fatalf("%+v", got)
		}
	}
}

func TestAPersonCanChooseARuleAnAgentRefused(t *testing.T) {
	m := &swarmModel{governance: model.GovernanceAutonomous, review: decision(false, "The older rule is clearer.")}
	m.soloLimit, m.teamLimit, m.readings = 60, 60, []string{reading("x", "answers", "none")}
	f := ruleFactory(t, m, "Parcels are big from 60 up.")
	old := onlyRule(t, f)
	m.readings = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}
	correct(t, f, "carl", answer(t, f, 54).CaseID, "50 and over is big now.", "big")
	learn(t, f)
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		if rule.ID == old.ID {
			continue
		}
		if rule.State != model.RulePaused {
			t.Fatalf("%+v", rule)
		}
		if on, err := f.ChooseRule(rule.ID, "ana", "It is our policy."); err != nil || on.State != model.RuleOn {
			t.Fatalf("%+v %v", on, err)
		}
	}
	if got := stateOf(t, f, old.ID); got.State != model.RulePaused {
		t.Fatalf("%+v", got)
	}
}

func TestAPersonCanStandBehindARuleThatIsOn(t *testing.T) {
	m := &swarmModel{governance: model.GovernanceAutonomous, soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 60 up.")
	old := onlyRule(t, f)
	if rule, err := f.ApproveRule(old.ID, "ana", "It is our policy."); err != nil || rule.ConfirmedBy != "ana" || rule.ConfirmedWhy != "It is our policy." {
		t.Fatalf("%+v %v", rule, err)
	}
	m.readings, m.review = []string{reading("Parcels are big from 50 up.", "answers", "none", old.ID)}, decision(true, "Newer is better.", old.ID)
	correct(t, f, "carl", answer(t, f, 54).CaseID, "50 and over is big now.", "big")
	learn(t, f)
	if got := stateOf(t, f, old.ID); got.State != model.RuleOn || len(m.ruleReviews) != 1 {
		t.Fatalf("%d reviews, %+v", len(m.ruleReviews), got)
	}
}

func TestARoundWithoutMoneyIsDoneAgain(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money")}
	f := ruleFactory(t, m)
	learn(t, f)
	id := onlyRule(t, f).ID
	waiting, err := f.Store.Get("lesson", id)
	if err != nil {
		t.Fatal(err)
	}
	waiting["id"], waiting["statement"] = "les_zz", "Parcels are big from 55 up."
	if err := f.Store.Put("lesson", "les_zz", waiting); err != nil {
		t.Fatal(err)
	}
	rewrite(t, f, "lesson", id, map[string]any{"impact": model.RuleImpact{Verdict: model.RuleTooEarly, Compared: 3, Fixed: 1}, "wait_reason": ""})
	nextRound(t, f, m)
	settleMore(t, f, 101)
	d, err := f.Store.Get("domain", "parcels")
	if err != nil {
		t.Fatal(err)
	}
	limit := d["spending_limit"]
	m.review = func(raw string) string {
		// The money is gone after the search for rules and before their test.
		rewrite(t, f, "domain", "parcels", map[string]any{"spending_limit": 0.000001})
		return decision(false, "It is not clear.")(raw)
	}
	learn(t, f)
	if rule := stateOf(t, f, id); rule.Impact.Compared != 3 {
		t.Fatalf("it was tested without money: %+v", rule.Impact)
	}
	m.review = decision(true, "The tests bear it out.")
	rewrite(t, f, "domain", "parcels", map[string]any{"spending_limit": limit})
	learn(t, f)
	if rule := stateOf(t, f, id); rule.Impact.Compared <= 3 {
		t.Fatalf("the round was not done again: %+v", rule.Impact)
	}
}

func TestAnEditedRuleIsTestedAndReviewedAnew(t *testing.T) {
	m := &swarmModel{soloLimit: 1000, teamLimit: 1000, found: discovered("Parcels are big from 50 up.", "money")}
	f := ruleFactory(t, m)
	learn(t, f)
	rule := onlyRule(t, f)
	nextRound(t, f, m)
	m.review = func(raw string) string {
		if len(m.ruleReviews) == 1 {
			// Someone rewords the rule while the reviewer thinks.
			if _, err := f.ConfirmUnderstanding(rule.ID, "ana", "Parcels are big from 2000 up.", nil); err != nil {
				t.Error(err)
			}
			return decision(false, "50 is too low.")(raw)
		}
		return decision(true, "It helps.")(raw)
	}
	learn(t, f)
	// The refusal was of the old words, and so were the test results.
	if got := onlyRule(t, f); got.State == model.RuleOn || got.State == model.RuleOff || got.Statement != "Parcels are big from 2000 up." || got.Review != nil || got.Impact != nil {
		t.Fatalf("%d reviews, %+v impact %+v", len(m.ruleReviews), got, got.Impact)
	}
}
