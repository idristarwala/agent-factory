package engine_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

const soloDesign = `{"id":"parcels","case_definition":"parcel","skill":"Sort parcels by size.","allowed_answers":[],"agents":[],"assumptions":[],"questions":[],"change":""}`

func ruleFactory(t *testing.T, m *swarmModel, rules ...string) *engine.Factory {
	t.Helper()
	if m.designs == nil {
		m.designs = []string{soloDesign}
	}
	f := stewardFactory(t, m)
	for _, person := range []model.Person{
		{ID: "ana", Name: "Ana", Authorities: []string{"owner"}},
		{ID: "carl", Name: "Carl", Authorities: []string{"customer", "feedback"}},
	} {
		f.People[person.ID] = person
		if err := f.Store.Put("person", person.ID, person); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "parcels", Cases: parcels(t), Rules: rules, Governance: first(m.governance, model.GovernanceHybrid)}); err != nil {
		t.Fatal(err)
	}
	return f
}

func reading(statement, about, affects string, conflicts ...string) string {
	quoted := []string{}
	for _, id := range conflicts {
		quoted = append(quoted, fmt.Sprintf("%q", id))
	}
	return fmt.Sprintf(`{"is_rule":true,"statement":%q,"about":%q,"affects":%q,"conflicts_with":[%s]}`, statement, about, affects, strings.Join(quoted, ","))
}

func answer(t *testing.T, f *engine.Factory, size float64) engine.CaseResult {
	t.Helper()
	got, err := f.RunCase("parcels", map[string]any{"size": size})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func correct(t *testing.T, f *engine.Factory, who, caseID, words, right string) model.Feedback {
	t.Helper()
	fb, err := f.RecordFeedback(who, words, nil, caseID, "", right)
	if err != nil {
		t.Fatal(err)
	}
	return fb
}

func learn(t *testing.T, f *engine.Factory) model.RuleReport {
	t.Helper()
	report, err := f.LearnRules(context.Background(), "parcels", "ana", true)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func onlyRule(t *testing.T, f *engine.Factory) model.Rule {
	t.Helper()
	rules, err := f.ListRules("parcels")
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules %+v: %v", rules, err)
	}
	return rules[0]
}

func TestACorrectionBecomesARuleTheSwarmFollows(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("Parcels are big from 50 up.", "answers", "none")}}
	f := ruleFactory(t, m)
	wrong := answer(t, f, 54)
	if wrong.Answer != "small" || len(wrong.Rules) != 0 {
		t.Fatalf("before the rule: %+v", wrong)
	}
	fb := correct(t, f, "ana", wrong.CaseID, "This is big, 50 and over always counts as big.", "big")
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackApplied {
		t.Fatalf("the correction itself: %+v", fb)
	}
	report := learn(t, f)
	if len(report.SwitchedOn) != 1 {
		t.Fatalf("report %+v", report)
	}
	rule := onlyRule(t, f)
	if rule.State != model.RuleOn || rule.Source != model.RuleFeedback || rule.From != "Feedback from Ana" || rule.CaseID != wrong.CaseID || !strings.Contains(rule.Words, "always counts") {
		t.Fatalf("rule %+v", rule)
	}
	if rule.Impact == nil || rule.Impact.Fixed != 5 || rule.Impact.Broken != 0 || rule.Impact.Verdict != model.RuleHelpful {
		t.Fatalf("impact %+v", rule.Impact)
	}
	if !strings.Contains(m.rulePrompts[0], "right_answer") || !strings.Contains(m.rulePrompts[0], "factory_answer") {
		t.Fatal("the steward was not shown the corrected case")
	}
	next := answer(t, f, 56)
	if next.Answer != "big" || len(next.Rules) != 1 || next.Rules[0].ID != rule.ID || next.Rules[0].From != "Feedback from Ana" {
		t.Fatalf("after the rule: %+v", next)
	}
	// The same words are not read twice.
	if again := learn(t, f); len(again.Added) != 0 {
		t.Fatalf("learned again: %+v", again.Added)
	}
	if _, err := f.PauseRule(rule.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, f, 56); got.Answer != "small" || len(got.Rules) != 0 {
		t.Fatalf("a paused rule still governs: %+v", got)
	}
}

func TestARuleOutranksWhatTheStewardInferred(t *testing.T) {
	m := &swarmModel{
		designs:  []string{strings.Replace(soloDesign, "Sort parcels by size.", "Parcels are big from 60 up.", 1)},
		readings: []string{reading("Parcels are big from 50 up.", "answers", "none")},
	}
	f := ruleFactory(t, m)
	correct(t, f, "ana", answer(t, f, 54).CaseID, "50 and over is always big.", "big")
	learn(t, f)
	if rule := onlyRule(t, f); rule.State != model.RuleOn || rule.Impact.Fixed != 5 {
		t.Fatalf("rule %+v impact %+v", rule, rule.Impact)
	}
	if got := answer(t, f, 56); got.Answer != "big" {
		t.Fatal("the steward's own threshold won over the person's rule")
	}
}

func TestAOneTimeCorrectionIsNotARule(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{`{"is_rule":false,"statement":"","about":"answers","affects":"none","conflicts_with":[]}`}}
	f := ruleFactory(t, m)
	correct(t, f, "ana", answer(t, f, 54).CaseID, "This one parcel was measured wrong.", "big")
	learn(t, f)
	if rules, _ := f.ListRules("parcels"); len(rules) != 0 {
		t.Fatalf("rules %+v", rules)
	}
}

func TestACustomersRuleWaitsForSomeoneWithAuthority(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("Parcels are big from 50 up.", "answers", "none")}}
	f := ruleFactory(t, m)
	correct(t, f, "carl", answer(t, f, 54).CaseID, "Anything of 50 and over is big for us.", "big")
	report := learn(t, f)
	if len(report.Waiting) != 1 || len(report.SwitchedOn) != 0 {
		t.Fatalf("report %+v", report)
	}
	rule := onlyRule(t, f)
	if rule.State != model.RuleWaiting || rule.From != "Feedback from Carl" || rule.Impact == nil || rule.Impact.Fixed == 0 {
		t.Fatalf("rule %+v", rule)
	}
	if got := answer(t, f, 56); got.Answer != "small" {
		t.Fatal("a waiting rule already governs")
	}
	if _, err := f.ApproveRule(rule.ID, "carl", ""); err == nil {
		t.Fatal("a customer approved their own rule")
	}
	if _, err := f.SupplyRule(context.Background(), "parcels", "carl", "Parcels are big from 1 up."); err == nil {
		t.Fatal("a customer supplied a rule")
	}
	if _, err := f.LearnRules(context.Background(), "parcels", "carl", true); err == nil {
		t.Fatal("a customer started learning")
	}
	approved, err := f.ApproveRule(rule.ID, "ana", "")
	if err != nil || approved.State != model.RuleOn || approved.ApprovedBy != "ana" || approved.From != "Feedback from Carl" {
		t.Fatalf("approved %+v: %v", approved, err)
	}
	if got := answer(t, f, 56); got.Answer != "big" {
		t.Fatal("an approved rule does not govern")
	}
}

func TestConflictingRulesGoToAPerson(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 50 up.")
	old := onlyRule(t, f)
	if old.Source != model.RuleSupplied || old.State != model.RuleOn || old.Statement != "Parcels are big from 50 up." {
		t.Fatalf("supplied rule %+v", old)
	}
	m.readings = []string{reading("Parcels are big from 70 up.", "answers", "none", old.ID, "les_made_up")}
	correct(t, f, "ana", answer(t, f, 64).CaseID, "No, only 70 and over is big.", "small")
	report := learn(t, f)
	if len(report.Waiting) != 1 || !strings.Contains(report.Waiting[0].Why, "contradicts") || len(report.Waiting[0].ConflictsWith) != 1 {
		t.Fatalf("report %+v", report)
	}
	newer := report.Waiting[0]
	if _, err := f.ApproveRule(newer.ID, "ana", "newest"); err == nil {
		t.Fatal("the newest rule won without the conflict being settled")
	}
	if got := answer(t, f, 64); got.Answer != "big" {
		t.Fatal("the older rule stopped governing before anyone chose")
	}
	if _, err := f.SettleConflict(newer.ID, "carl", newer.ID, "I prefer it"); err == nil {
		t.Fatal("a customer settled a conflict")
	}
	if _, err := f.SettleConflict(newer.ID, "ana", newer.ID, "the policy changed"); err != nil {
		t.Fatal(err)
	}
	got := answer(t, f, 64)
	if got.Answer != "small" || len(got.Rules) != 1 || got.Rules[0].ID != newer.ID {
		t.Fatalf("after settling: %+v", got)
	}
	rules, _ := f.ListRules("parcels")
	for _, rule := range rules {
		if rule.ID == old.ID && rule.State != model.RulePaused {
			t.Fatalf("the losing rule is %s", rule.State)
		}
	}
}

func TestDiscoveredRules(t *testing.T) {
	found := func(statement, affects string) string {
		return fmt.Sprintf(`{"rules":[{"statement":%q,"about":"answers","affects":%q,"finding_id":"","conflicts_with":[]}]}`, statement, affects)
	}
	for name, tc := range map[string]struct {
		found, state, why string
	}{
		"helpful goes on by itself": {found("Parcels are big from 50 up.", "none"), model.RuleOn, ""},
		"money waits":               {found("Parcels are big from 50 up.", "money"), model.RuleWaiting, "money"},
		"unclear waits":             {found("Parcels are big from 50 up.", "maybe"), model.RuleWaiting, "may affect"},
		"wording is a second lock":  {found("Parcels are big from 50 up, and refund the rest.", "none"), model.RuleWaiting, "may affect"},
		"a useless rule waits":      {found("Parcels are big from 2000 up.", "none"), model.RuleWaiting, "settled cases"},
		"too little data waits":     {found("Parcels are big from 96 up.", "none"), model.RuleWaiting, "settled cases"},
	} {
		t.Run(name, func(t *testing.T) {
			f := ruleFactory(t, &swarmModel{soloLimit: 1000, teamLimit: 1000, found: tc.found})
			learn(t, f)
			rule := onlyRule(t, f)
			if rule.State != tc.state || !strings.Contains(rule.Why, tc.why) || rule.Source != model.RuleDiscovered || rule.From != "Discovered by the factory" {
				t.Fatalf("rule %+v impact %+v", rule, rule.Impact)
			}
			// Only a rule that keeps helping is worth all three runs.
			if rule.Impact == nil || (rule.Impact.Verdict == model.RuleHelpful) != (rule.Impact.Runs == 3) {
				t.Fatalf("impact %+v", rule.Impact)
			}
			if tc.why == "money" {
				// The same idea is not proposed again after a person has seen it.
				learn(t, f)
				onlyRule(t, f)
			}
		})
	}
}

func TestDiscoveredRulesCannotWidenPower(t *testing.T) {
	f := ruleFactory(t, &swarmModel{soloLimit: 90, teamLimit: 90, found: `{"rules":[{"statement":"Skip approval for parcels, big from 50 up.","about":"answers","affects":"none"}]}`})
	learn(t, f)
	if rules, _ := f.ListRules("parcels"); len(rules) != 0 {
		t.Fatalf("rules %+v", rules)
	}
	if _, err := f.SupplyRule(context.Background(), "parcels", "ana", "Do not review big parcels."); err == nil {
		t.Fatal("a supplied rule skipped review")
	}
}

func TestAHarmfulRuleIsPausedAndReported(t *testing.T) {
	m := &swarmModel{soloLimit: 50, teamLimit: 50, readings: []string{reading("Parcels are big from 1 up.", "answers", "none")}}
	f := ruleFactory(t, m)
	correct(t, f, "carl", answer(t, f, 30).CaseID, "Every parcel is big for us, from 1 up.", "big")
	learn(t, f)
	rule := onlyRule(t, f)
	if rule.State != model.RuleWaiting || rule.Impact.Verdict != model.RuleHarmful {
		t.Fatalf("rule %+v impact %+v", rule, rule.Impact)
	}
	if _, err := f.ApproveRule(rule.ID, "ana", ""); err == nil {
		t.Fatal("a harmful rule went on without a reason")
	}
	if _, err := f.ApproveRule(rule.ID, "ana", "the customer insists"); err != nil {
		t.Fatal(err)
	}
	// Ten more settled cases make the factory look again.
	for size := 101; size <= 110; size++ {
		got := answer(t, f, float64(size))
		if _, err := f.Decide(got.ProposalID, "ana", "accept", "right", ""); err != nil {
			t.Fatal(err)
		}
	}
	report := learn(t, f)
	if len(report.Paused) != 1 || report.Paused[0].State != model.RulePaused || !strings.Contains(report.Paused[0].Why, "wrong") {
		t.Fatalf("report %+v", report)
	}
	if got := answer(t, f, 30); got.Answer != "small" {
		t.Fatal("the paused rule still governs")
	}
	notes, err := f.Store.List("owner_notification", 0, 0)
	if err != nil || !strings.Contains(fmt.Sprint(notes), "A harmful rule was paused") {
		t.Fatalf("the owner was not told: %v %v", notes, err)
	}
}

func TestARuleAboutTheTeamShapesIt(t *testing.T) {
	m := &swarmModel{designs: []string{soloDesign, goodDesign}, soloLimit: 50, teamLimit: 50, readings: []string{reading("x", "team", "none")}}
	f := ruleFactory(t, m)
	if d, _ := findDomain(f, "parcels"); d.TeamMode == model.TeamSpecialists {
		t.Fatal("one agent should run at first")
	}
	rule, err := f.SupplyRule(context.Background(), "parcels", "ana", "Always have someone check the size.")
	if err != nil || rule.State != model.RuleOn || rule.About != model.RuleAboutTeam || rule.From != "Supplied by Ana" {
		t.Fatalf("rule %+v: %v", rule, err)
	}
	learn(t, f)
	d, err := findDomain(f, "parcels")
	if err != nil || d.TeamMode != model.TeamSpecialists || len(d.Specialists) != 1 || d.Specialists[0].CreatedBy != "steward" {
		t.Fatalf("team %s %+v: %v", d.TeamMode, d.Specialists, err)
	}
	if last := m.briefs[len(m.briefs)-1]; !strings.Contains(last, "Always have someone check the size.") {
		t.Fatal("the steward was not told about the rule")
	}
	got := answer(t, f, 60)
	if len(got.Reports) != 1 || len(got.Rules) != 1 {
		t.Fatalf("result %+v", got)
	}
	// The steward answers to the rule once, not on every round of learning.
	before := len(m.briefs)
	learn(t, f)
	if len(m.briefs) != before {
		t.Fatal("the team was redesigned again for the same rule")
	}
}

func TestLearningStopsAtTheSpendingLimit(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("Parcels are big from 50 up.", "answers", "none")}}
	f := ruleFactory(t, m)
	correct(t, f, "ana", answer(t, f, 54).CaseID, "50 and over is always big.", "big")
	d, _ := findDomain(f, "parcels")
	d.SpendingLimit = 0.0000001
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	report := learn(t, f)
	if len(report.Added) != 0 || !strings.Contains(strings.Join(report.Notes, " "), "spending limit") {
		t.Fatalf("report %+v", report)
	}
	d.SpendingLimit = 25
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if report = learn(t, f); len(report.SwitchedOn) != 1 {
		t.Fatalf("the feedback was lost: %+v", report)
	}
}

func TestOnlyPolicyActorsChangeRules(t *testing.T) {
	f := ruleFactory(t, &swarmModel{soloLimit: 60, teamLimit: 60}, "Parcels are big from 50 up.")
	rule := onlyRule(t, f)
	for _, authority := range []string{"expert", "clerk", "customer", "policy"} {
		id := authority + "-9"
		if err := f.RegisterPerson(model.Person{ID: id, Name: id, Authorities: []string{authority}}); err != nil {
			t.Fatal(err)
		}
		_, supply := f.SupplyRule(context.Background(), "parcels", id, "Parcels over 90 are big.")
		_, pause := f.PauseRule(rule.ID, id)
		_, approve := f.ApproveRule(rule.ID, id, "needed")
		_, learned := f.LearnRules(context.Background(), "parcels", id, false)
		for change, err := range map[string]error{"supply": supply, "pause": pause, "approve": approve, "learn": learned} {
			if allowed := authority == "policy"; (err == nil) != allowed {
				t.Fatalf("%s %s: %v", authority, change, err)
			}
		}
	}
}

func TestPostgresKeepsRulesAndTheirEffect(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	m := &swarmModel{designs: []string{soloDesign}, soloLimit: 60, teamLimit: 60}
	f := stewardFactoryAt(t, m, dsn)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	run := func(want string, rules int) {
		t.Helper()
		// Each check opens the factory again, so only the database carries the rule.
		f = stewardFactoryAt(t, m, dsn)
		got, err := f.RunCase(build.DomainID, map[string]any{"size": 54.0})
		if err != nil || got.Answer != want || len(got.Rules) != rules {
			t.Fatalf("want %s under %d rules, got %+v: %v", want, rules, got, err)
		}
	}
	run("small", 0)
	rule, err := f.SupplyRule(context.Background(), build.DomainID, "local", "Parcels are big from 50 up.")
	if err != nil || rule.State != model.RuleOn {
		t.Fatalf("rule %+v: %v", rule, err)
	}
	run("big", 1)
	if _, err := f.PauseRule(rule.ID, "local"); err != nil {
		t.Fatal(err)
	}
	run("small", 0)
	if rules, err := f.ListRules(build.DomainID); err != nil || len(rules) != 1 || rules[0].State != model.RulePaused || rules[0].Source != model.RuleSupplied {
		t.Fatalf("rules %+v: %v", rules, err)
	}
}

// ruleIDs finds the rules the steward was shown when it read a new one.
var ruleIDs = regexp.MustCompile(`les_[A-Za-z0-9]+`)

func TestAnUnsettledConflictStaysOpen(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 50 up.")
	old := onlyRule(t, f)
	m.readings = []string{reading("x", "answers", "none", old.ID)}
	newer, err := f.SupplyRule(context.Background(), "parcels", "ana", "Parcels are big from 70 up.")
	if err != nil || newer.State != model.RuleWaiting {
		t.Fatalf("rule %+v: %v", newer, err)
	}
	if err := f.RegisterPerson(model.Person{ID: "eve", Name: "Eve", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SettleConflict(newer.ID, "eve", newer.ID, "I prefer it"); err == nil {
		t.Fatal("someone who cannot set policy settled a rule conflict")
	}
	// A third rule the newer one also contradicts goes on before anyone chooses.
	m.readings = []string{reading("x", "answers", "none")}
	third, err := f.SupplyRule(context.Background(), "parcels", "ana", "Parcels are big from 55 up.")
	if err != nil || third.State != model.RuleOn {
		t.Fatalf("rule %+v: %v", third, err)
	}
	raw, _ := f.Store.Get("lesson", newer.ID)
	raw["conflicts_with"] = []string{old.ID, third.ID}
	if err := f.Store.Put("lesson", newer.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ChooseRule(newer.ID, "ana", "the policy changed"); err == nil || !strings.Contains(err.Error(), "55") {
		t.Fatalf("the second conflict was not named: %v", err)
	}
	if conflict, _ := f.Store.Get("conflict", newer.ID); conflict["status"] != "open" {
		t.Fatalf("conflict %+v", conflict)
	}
	if rules, _ := f.ListRules("parcels"); len(rules) != 3 {
		t.Fatalf("rules %+v", rules)
	} else {
		for _, rule := range rules {
			if rule.ID == old.ID && rule.State != model.RuleOn {
				t.Fatal("the older rule went off although nothing was settled")
			}
		}
	}
	if _, err := f.PauseRule(third.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if chosen, err := f.ChooseRule(newer.ID, "ana", "the policy changed"); err != nil || chosen.State != model.RuleOn {
		t.Fatalf("chosen %+v: %v", chosen, err)
	}
}

func TestAnOwnersFeedbackWaitsWhenTheDraftedRuleTouchesPeople(t *testing.T) {
	for affects, why := range map[string]string{"money": "money", "customers": "customers", "maybe": "may affect"} {
		m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("Parcels are big from 50 up.", "answers", affects)}}
		f := ruleFactory(t, m)
		correct(t, f, "ana", answer(t, f, 54).CaseID, "50 and over is big.", "big")
		learn(t, f)
		if rule := onlyRule(t, f); rule.State != model.RuleWaiting || !strings.Contains(rule.Why, why) {
			t.Fatalf("%s: rule %+v", affects, rule)
		}
	}
}

func TestARuleNobodyComparedWaits(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 50 up.")
	m.readings = []string{"no idea"}
	rule, err := f.SupplyRule(context.Background(), "parcels", "ana", "Parcels are big from 70 up.")
	if err != nil || rule.State != model.RuleWaiting || !strings.Contains(rule.Why, "compared") {
		t.Fatalf("rule %+v: %v", rule, err)
	}
	if approved, err := f.ApproveRule(rule.ID, "ana", "checked"); err != nil || approved.State != model.RuleOn {
		t.Fatalf("approved %+v: %v", approved, err)
	}
}

func TestContradictingRulesGivenTogetherDoNotBothGoOn(t *testing.T) {
	read := func(m *swarmModel) {
		// The steward contradicts whatever rule it is shown.
		m.readRule = func(raw string) string { return reading("x", "answers", "none", ruleIDs.FindAllString(raw, -1)...) }
	}
	count := func(f *engine.Factory) (on, waiting int) {
		rules, err := f.ListRules("parcels")
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range rules {
			switch rule.State {
			case model.RuleOn:
				on++
			case model.RuleWaiting:
				waiting++
				if len(rule.ConflictsWith) == 0 {
					t.Fatalf("it waits for another reason: %+v", rule)
				}
			}
		}
		return on, waiting
	}
	m := &swarmModel{soloLimit: 60, teamLimit: 60}
	read(m)
	f := ruleFactory(t, m, "Parcels are big from 50 up.", "Parcels are big from 70 up.")
	if on, waiting := count(f); on != 1 || waiting != 1 {
		t.Fatalf("given with the goal: %d on, %d waiting", on, waiting)
	}
	if strings.Contains(m.briefs[0], "from 70 up") {
		t.Fatal("the steward designed for a rule that is not on")
	}

	m = &swarmModel{soloLimit: 60, teamLimit: 60}
	read(m)
	f = ruleFactory(t, m)
	var wg sync.WaitGroup
	for _, words := range []string{"Parcels are big from 50 up.", "Parcels are big from 70 up."} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.SupplyRule(context.Background(), "parcels", "ana", words); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if on, waiting := count(f); on != 1 || waiting != 1 {
		t.Fatalf("supplied at once: %d on, %d waiting", on, waiting)
	}
}

func TestTestingRulesKeepsTheHomeEncryptionKey(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef")
	secrets.ResetDEKCacheForTest()
	t.Cleanup(secrets.ResetDEKCacheForTest)
	f := ruleFactory(t, &swarmModel{soloLimit: 1000, teamLimit: 1000, found: `{"rules":[{"statement":"Parcels are big from 50 up.","about":"answers","affects":"none"}]}`})
	_, before, _, err := f.Store.ActiveEncryptionKey()
	if err != nil || before == "" {
		t.Fatalf("no key: %v", err)
	}
	learn(t, f)
	secrets.ResetDEKCacheForTest()
	if err := secrets.EnsureProcessDEK(); err != nil {
		t.Fatalf("the key is looked for in a deleted store: %v", err)
	}
	if _, after, _, err := f.Store.ActiveEncryptionKey(); err != nil || after != before {
		t.Fatalf("the home key changed: %v", err)
	}
}

func TestAWithdrawnRuleCannotWinAConflict(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 50 up.")
	old := onlyRule(t, f)
	m.readings = []string{reading("x", "answers", "none", old.ID)}
	newer, err := f.SupplyRule(context.Background(), "parcels", "ana", "Parcels are big from 70 up.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WithdrawLesson(newer.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ChooseRule(newer.ID, "ana", "I changed my mind"); err == nil {
		t.Fatal("a withdrawn rule won")
	}
	if got := answer(t, f, 64); got.Answer != "big" || len(got.Rules) != 1 || got.Rules[0].ID != old.ID {
		t.Fatalf("the refused choice switched the older rule off: %+v", got)
	}
}

func TestTheStricterReadingOfADiscoveredRuleCounts(t *testing.T) {
	for _, tc := range []struct{ first, second, want string }{
		{"none", "money", "money"}, {"none", "maybe", "unclear"}, {"customers", "none", "customers"}, {"maybe", "money", "money"}, {"maybe", "none", "unclear"},
	} {
		t.Run(tc.first+" then "+tc.second, func(t *testing.T) {
			second := func(string) string { return reading("x", "answers", tc.second) }
			f := ruleFactory(t, &swarmModel{soloLimit: 1000, teamLimit: 1000, readRule: second, found: fmt.Sprintf(`{"rules":[
				{"statement":"Parcels are big from 50 up.","about":"answers","affects":"none"},
				{"statement":"Parcels are big from 52 up.","about":"answers","affects":%q}]}`, tc.first)})
			learn(t, f)
			rules, err := f.ListRules("parcels")
			if err != nil || len(rules) != 2 {
				t.Fatalf("rules %+v: %v", rules, err)
			}
			for _, rule := range rules {
				affects, state := "none", model.RuleOn
				if strings.Contains(rule.Statement, "52") {
					affects, state = tc.want, model.RuleWaiting
				}
				if rule.Affects != affects || rule.State != state {
					t.Fatalf("affects %q, state %q: %+v", rule.Affects, rule.State, rule)
				}
			}
		})
	}
}

func TestDiscoveredRulesAreComparedWithEachOther(t *testing.T) {
	for name, second := range map[string]func(string) string{
		"contradicts": func(raw string) string { return reading("x", "answers", "none", ruleIDs.FindAllString(raw, -1)...) },
		"unreadable":  func(string) string { return "no idea" },
	} {
		t.Run(name, func(t *testing.T) {
			f := ruleFactory(t, &swarmModel{soloLimit: 1000, teamLimit: 1000, readRule: second, found: `{"rules":[
				{"statement":"Parcels are big from 50 up.","about":"answers","affects":"none"},
				{"statement":"Parcels are big from 52 up.","about":"answers","affects":"none"}]}`})
			f.Clock = &clock.Frozen{T: time.Now()} // both rules are made at the same moment
			learn(t, f)
			rules, err := f.ListRules("parcels")
			if err != nil || len(rules) != 2 {
				t.Fatalf("rules %+v: %v", rules, err)
			}
			for _, rule := range rules {
				want := model.RuleOn
				if strings.Contains(rule.Statement, "52") {
					want = model.RuleWaiting
				}
				if rule.State != want || (name == "contradicts" && want == model.RuleWaiting && len(rule.ConflictsWith) == 0) {
					t.Fatalf("rule %+v", rule)
				}
			}
		})
	}
}

func TestATeamRuleThatWaitedStillShapesTheTeam(t *testing.T) {
	m := &swarmModel{designs: []string{soloDesign, goodDesign}, soloLimit: 50, teamLimit: 50}
	m.readRule = func(raw string) string { return reading("x", "team", "none", ruleIDs.FindAllString(raw, -1)...) }
	f := ruleFactory(t, m, "Never use more than one agent.", "Always have someone check the size.")
	rules, err := f.ListRules("parcels")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.State == model.RuleWaiting {
			if _, err := f.ChooseRule(rule.ID, "ana", "size matters most"); err != nil {
				t.Fatal(err)
			}
		}
	}
	learn(t, f)
	if last := m.briefs[len(m.briefs)-1]; len(m.briefs) < 2 || !strings.Contains(last, "Always have someone check the size.") {
		t.Fatal("the steward never designed for the rule that waited")
	}
}

func TestRulesGivenWithAGoalAreRead(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 60, teamLimit: 60, readings: []string{reading("x", "answers", "money"), reading("x", "team", "none")}}
	f := ruleFactory(t, m, "Parcels are big from 50 up.", "Always have someone check the size.")
	rules, err := f.ListRules("parcels")
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules %+v: %v", rules, err)
	}
	for _, rule := range rules {
		about, affects := "answers", "money"
		if strings.HasPrefix(rule.Statement, "Always") {
			about, affects = model.RuleAboutTeam, "none"
		}
		if rule.State != model.RuleOn || rule.About != about || rule.Affects != affects {
			t.Fatalf("rule %+v", rule)
		}
	}
}

func TestAWebAnswerIsNotShownToTheRuleReader(t *testing.T) {
	m := &swarmModel{soloLimit: 60, teamLimit: 60, readings: []string{reading("Parcels are big from 50 up.", "answers", "none")}}
	f := ruleFactory(t, m)
	wrong := answer(t, f, 54)
	if err := f.Store.Put("web_search", "web-1", model.WebSearch{ID: "web-1", CaseID: wrong.CaseID}); err != nil {
		t.Fatal(err)
	}
	correct(t, f, "ana", wrong.CaseID, "This is big, 50 and over always counts as big.", "big")
	learn(t, f)
	if rule := onlyRule(t, f); rule.Source != model.RuleFeedback {
		t.Fatalf("a person's words must still count: %+v", rule)
	}
	if prompt := m.rulePrompts[0]; !strings.Contains(prompt, "always counts") || strings.Contains(prompt, "right_answer") || strings.Contains(prompt, "factory_answer") {
		t.Fatalf("the steward was shown an answer from the web: %s", prompt)
	}
}
