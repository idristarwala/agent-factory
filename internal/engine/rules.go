package engine

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	rulePending       = "pending"
	ruleAlpha         = 0.05
	ruleMinNeutral    = 20
	ruleMaxCases      = 60
	ruleDiscoveryRuns = 3
	ruleActor         = "factory"
)

// ListRules returns every rule of a domain, newest first, with its source and
// what the measured results say about it.
func (f *Factory) ListRules(domainID string) ([]model.Rule, error) {
	if _, err := f.getDomain(domainID); err != nil {
		return nil, err
	}
	lessons, err := f.domainRules(domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.Rule, 0, len(lessons))
	for i := len(lessons) - 1; i >= 0; i-- {
		out = append(out, f.ruleView(lessons[i]))
	}
	return out, nil
}

// domainRules returns the stored rules, oldest first.
func (f *Factory) domainRules(domainID string) ([]model.Lesson, error) {
	rows, err := f.findDomain("lesson", domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.Lesson, 0, len(rows))
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, lesson)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (f *Factory) ruleView(lesson model.Lesson) model.Rule {
	rule := model.Rule{
		RuleRef: f.ruleRef(lesson), DomainID: lesson.DomainID, State: ruleState(lesson), Why: lesson.WaitReason,
		About: lesson.About, Affects: lesson.Affects, ActorID: lesson.SourceActorID, CaseID: lesson.OriginCaseID,
		FindingID: lesson.SourceFindingID, ConflictsWith: lesson.ConflictsWith, ApprovedBy: lesson.ActivatedBy,
		ConfirmedBy: lesson.PolicyConfirmedBy, ConfirmedWhy: lesson.OverrideReason,
		Outside: lesson.UntrustedSource, Review: lesson.Review, Impact: lesson.Impact, CreatedAt: lesson.CreatedAt,
	}
	if rule.Review != nil && rule.Review.By == "" {
		rule.Review = nil // Nobody has decided yet.
	}
	if rule.State == model.RuleTesting && lesson.Impact != nil {
		if d, err := f.getDomain(lesson.DomainID); err == nil {
			rule.Why = testsAgainst(lesson, d, *lesson.Impact)
		}
	}
	if rule.State == model.RulePaused {
		rule.Why = first(asString(lesson.Evidence["pause_reason"]), rule.Why)
	}
	if rule.State == model.RuleWaiting && rule.Why == "" {
		rule.Why = "a person needs to confirm it"
	}
	if lesson.OriginFeedbackID != "" {
		if raw, _ := f.Store.Get("feedback", lesson.OriginFeedbackID); raw != nil {
			rule.Words = learning.ScrubPersonal(asString(raw["original_words"]))
		}
	}
	return rule
}

func ruleState(lesson model.Lesson) string {
	switch lesson.State {
	case model.LessonActive:
		return model.RuleOn
	case model.LessonPaused:
		return model.RulePaused
	case model.LessonClosed:
		return model.RuleOff
	}
	if lesson.About != "" && lesson.WaitReason == "" {
		return model.RuleTesting
	}
	return model.RuleWaiting
}

func (f *Factory) ruleRef(lesson model.Lesson) model.RuleRef {
	ref := model.RuleRef{ID: lesson.ID, Statement: lesson.Statement, Source: lesson.Source}
	if ref.Source == "" {
		// Lessons from before rules had a source.
		ref.Source = model.RuleFeedback
		if lesson.Provenance != "" && lesson.Provenance != "person" {
			ref.Source = model.RuleDiscovered
		}
	}
	name := ""
	if lesson.SourceActorID != "" {
		if person, err := f.person(lesson.SourceActorID); err == nil {
			name = first(person.Name, person.ID)
		}
	}
	switch {
	case ref.Source == model.RuleDiscovered:
		ref.From = "Discovered by the factory"
	case ref.Source == model.RuleSupplied && name == "":
		ref.From = "Supplied up front"
	case ref.Source == model.RuleSupplied:
		ref.From = "Supplied by " + name
	case name == "":
		ref.From = "Feedback from a person"
	default:
		ref.From = "Feedback from " + name
	}
	return ref
}

func (f *Factory) ruleRefs(lessonIDs []string) []model.RuleRef {
	var out []model.RuleRef
	for _, id := range lessonIDs {
		if lesson, err := f.getLesson(id); err == nil {
			out = append(out, f.ruleRef(lesson))
		}
	}
	return out
}

// activeRules returns the rules the domain's current configuration runs with.
func (f *Factory) activeRules(d model.Domain) []model.Lesson {
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil
	}
	var out []model.Lesson
	for _, id := range cfg.ActiveLessonIDs {
		if lesson, err := f.getLesson(id); err == nil && lesson.State == model.LessonActive {
			out = append(out, lesson)
		}
	}
	return out
}

func (f *Factory) activeRuleStatements(domainID string) []string {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil
	}
	return ruleStatements(f.activeRules(d))
}

func ruleStatements(rules []model.Lesson) []string {
	var out []string
	for _, rule := range rules {
		out = append(out, rule.Statement)
	}
	return out
}

// withRules puts the rules after the working instructions and above them in
// force. The instructions hold what the steward inferred; a person's rule, or
// one that passed testing, corrects them. Older lessons stay scoped guidance.
func withRules(instructions string, applicable []model.Lesson) string {
	var lines []string
	for _, lesson := range applicable {
		if lesson.About != "" {
			lines = append(lines, "- "+lesson.Statement)
		}
	}
	if len(lines) == 0 {
		return instructions
	}
	return instructions + "\n\nRules that govern this job. Where a rule and the instructions above disagree, the rule is right: replace the part it contradicts, including any threshold, condition, order or default, and keep the rest. No rule replaces missing evidence or widens what you may do.\n" + strings.Join(lines, "\n")
}

func aboutTeam(rules []model.Lesson) []model.Lesson {
	var out []model.Lesson
	for _, rule := range rules {
		if rule.About == model.RuleAboutTeam {
			out = append(out, rule)
		}
	}
	return out
}

// requireRuleAuthority refuses anyone who may not set policy for the domain.
func (f *Factory) requireRuleAuthority(actorID string, d model.Domain) error {
	if buildCaller(actorID) == "" {
		return nil
	}
	if !f.canSetRules(actorID, d) {
		return f.refuse("Rules", "a rule needs someone who can set policy for this domain")
	}
	return nil
}

func (f *Factory) canSetRules(actorID string, d model.Domain) bool {
	person, err := f.person(actorID)
	if err != nil {
		return false
	}
	return hasAuthority(person, d, "policy") || contains(person.Authorities, "policy") || contains(person.Authorities, "owner")
}

// SupplyRule adds a rule a person already knows. It is on at once, unless it
// contradicts a rule that is on.
func (f *Factory) SupplyRule(ctx context.Context, domainID, actorID, words string) (model.Rule, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Rule{}, err
	}
	if err := f.requireRuleAuthority(actorID, d); err != nil {
		return model.Rule{}, err
	}
	for try := 1; ; try++ {
		known := f.rulesInPlay(d)
		lesson, err := f.suppliedRule(ctx, d, buildCaller(actorID), words, known)
		if err != nil {
			return model.Rule{}, err
		}
		f.ruleMu.Lock()
		if d, err = f.getDomain(domainID); err != nil {
			f.ruleMu.Unlock()
			return model.Rule{}, err
		}
		// Another rule may have arrived while the steward compared this one.
		if f.stewardLive() && hasNewRule(f.rulesInPlay(d), known) {
			if try < 3 {
				f.ruleMu.Unlock()
				continue
			}
			lesson.WaitReason = "other rules kept changing while it was compared with them"
		}
		lesson, err = f.adoptSuppliedRule(lesson)
		f.ruleMu.Unlock()
		return f.ruleView(lesson), err
	}
}

// rulesInPlay are the rules that are on and those being tested, which may go on
// next. A new rule is compared with all of them.
func (f *Factory) rulesInPlay(d model.Domain) []model.Lesson {
	out := f.activeRules(d)
	rules, err := f.domainRules(d.ID)
	if err != nil {
		return out
	}
	for _, rule := range rules {
		if ruleState(rule) == model.RuleTesting {
			out = append(out, rule)
		}
	}
	return out
}

// keepRead stores a rule the steward read, for testing. When another rule arrived
// during the reading, nobody has compared the two, so a person decides.
func (f *Factory) keepRead(lesson model.Lesson, known []model.Lesson, report *model.RuleReport) error {
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return err
	}
	if hasNewRule(f.rulesInPlay(d), known) {
		lesson.WaitReason = "another rule arrived while it was compared with the others"
	}
	if err := f.save("lesson", lesson.ID, lesson); err != nil {
		return err
	}
	report.Added = append(report.Added, f.ruleView(lesson))
	if lesson.WaitReason != "" {
		f.askOwner(lesson)
		report.Waiting = append(report.Waiting, f.ruleView(lesson))
	}
	return nil
}

func hasNewRule(now, known []model.Lesson) bool {
	seen := map[string]bool{}
	for _, rule := range known {
		seen[rule.ID] = true
	}
	for _, rule := range now {
		if !seen[rule.ID] {
			return true
		}
	}
	return false
}

// suppliedRule reads a supplied rule without storing it, and compares it with
// the known ones. The person's own words stay the rule.
func (f *Factory) suppliedRule(ctx context.Context, d model.Domain, actorID, words string, known []model.Lesson) (model.Lesson, error) {
	words = strings.TrimSpace(words)
	if words == "" {
		return model.Lesson{}, f.refuse("Rules", "a rule needs some words")
	}
	if learning.AsksToWidenPower(words) {
		return model.Lesson{}, f.refuse("Rules", "a rule cannot widen access or skip safeguards")
	}
	lesson := f.newRule(d.ID, words, model.RuleSupplied)
	lesson.SourceActorID = actorID
	if f.stewardLive() {
		reading, err := f.readRule(ctx, d, map[string]any{"rule": words}, known)
		if err == nil {
			lesson.About, lesson.Affects = reading.About, reading.Affects
			lesson.ConflictsWith = reading.ConflictsWith
		} else if len(known) > 0 {
			// It may contradict a rule that is on, and nobody has checked.
			lesson.WaitReason = "it could not be compared with the other rules"
		}
	}
	return lesson, nil
}

func (f *Factory) adoptSuppliedRule(lesson model.Lesson) (model.Lesson, error) {
	if err := f.save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	if other, clash := f.ruleConflict(lesson); clash {
		return f.holdForConflict(lesson, other)
	}
	if lesson.WaitReason != "" {
		f.askOwner(lesson)
		return lesson, nil
	}
	return f.switchOnRule(lesson, first(lesson.SourceActorID, "local"))
}

func (f *Factory) newRule(domainID, statement, source string) model.Lesson {
	provenance, authority := "person", "owner"
	if source == model.RuleDiscovered {
		provenance, authority = "steward", "none"
	}
	return model.Lesson{
		ID: ids.New("les"), DomainID: domainID, Statement: learning.ScrubPersonal(strings.TrimSpace(statement)),
		Scope: map[string]any{"kind": "all"}, Authority: authority, Owner: authority, State: model.LessonCaptured,
		Evidence: map[string]any{}, Effect: map[string]any{}, RelatedLessonIDs: []string{}, CreatedAt: f.ruleTime(domainID),
		Provenance: provenance, Source: source, About: "answers",
	}
}

// ruleTime is now, or just after the domain's newest rule when the clock has
// not moved since. Rules are read in the order they were made, and a coarse
// clock gives two of them the same time.
func (f *Factory) ruleTime(domainID string) string {
	now := f.Clock.NowISO()
	rules, err := f.domainRules(domainID)
	if err != nil || len(rules) == 0 || rules[len(rules)-1].CreatedAt < now {
		return now
	}
	last, err := clock.Parse(rules[len(rules)-1].CreatedAt)
	if err != nil {
		return now
	}
	return clock.Format(last.Add(time.Nanosecond))
}

// ApproveRule switches on a rule that waits for a person, or that was paused.
// A rule measured as harmful needs a reason.
func (f *Factory) ApproveRule(ruleID, actorID, reason string) (model.Rule, error) {
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	lesson, d, err := f.ruleForChange(ruleID, actorID)
	if err != nil {
		return model.Rule{}, err
	}
	if lesson.State == model.LessonActive {
		if lesson.About != "" {
			// Agents leave a rule alone once a person stands behind it.
			lesson.PolicyConfirmedBy = first(actorID, "local")
			lesson.OverrideReason = first(strings.TrimSpace(reason), lesson.OverrideReason)
			err = f.save("lesson", lesson.ID, lesson)
		}
		return f.ruleView(lesson), err
	}
	if lesson.State == model.LessonClosed {
		return model.Rule{}, f.refuse("Rules", "this rule was switched off for good; add it again instead")
	}
	if lesson.Impact != nil && lesson.Impact.Verdict == model.RuleHarmful && strings.TrimSpace(reason) == "" {
		return model.Rule{}, f.refuse("Rules", "this rule was measured as harmful; say why it should be on anyway")
	}
	if other, clash := f.ruleConflict(lesson); clash {
		if _, err := f.holdForConflict(lesson, other); err != nil {
			return model.Rule{}, err
		}
		return model.Rule{}, f.refuse("Rules", "it contradicts a rule that is on: "+other.Statement+". Pause that rule first, or choose between the two")
	}
	lesson.OverrideReason = strings.TrimSpace(reason)
	lesson.Kind, lesson.PolicyConfirmedBy = model.LessonPolicy, first(actorID, "local")
	lesson, err = f.switchOnRule(lesson, first(actorID, "local"))
	if err != nil {
		return model.Rule{}, err
	}
	_ = d
	return f.ruleView(lesson), nil
}

// PauseRule switches a rule off until someone approves it again.
func (f *Factory) PauseRule(ruleID, actorID string) (model.Rule, error) {
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	lesson, _, err := f.ruleForChange(ruleID, actorID)
	if err != nil {
		return model.Rule{}, err
	}
	name := "a person"
	if person, err := f.person(actorID); err == nil {
		name = first(person.Name, person.ID)
	}
	if state := ruleState(lesson); lesson.About != "" && (state == model.RuleWaiting || state == model.RuleTesting) {
		// Nobody switches it on any more, until a person does.
		lesson.State, lesson.WaitReason = model.LessonPaused, ""
		markPaused(&lesson, first(actorID, "local"), "paused by "+name)
		if err := f.save("lesson", lesson.ID, lesson); err != nil {
			return model.Rule{}, err
		}
		f.event("pause_lesson", map[string]any{"lesson_id": lesson.ID, "reason": "paused by " + name})
		return f.ruleView(lesson), f.closeConflict(lesson, false, first(actorID, "local"), "paused by "+name)
	}
	if lesson.State != model.LessonActive {
		return model.Rule{}, f.refuse("Rules", "this rule is already off")
	}
	if _, err := f.pauseLessonAs(ruleID, first(actorID, "local"), "paused by "+name); err != nil {
		return model.Rule{}, err
	}
	lesson, err = f.getLesson(ruleID)
	return f.ruleView(lesson), err
}

func (f *Factory) ruleForChange(ruleID, actorID string) (model.Lesson, model.Domain, error) {
	raw, err := f.Store.Get("lesson", ruleID)
	if err != nil {
		return model.Lesson{}, model.Domain{}, err
	}
	if raw == nil {
		return model.Lesson{}, model.Domain{}, errs.NewNotFound("unknown rule " + ruleID)
	}
	lesson, err := decode[model.Lesson](raw)
	if err != nil {
		return lesson, model.Domain{}, err
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return lesson, d, err
	}
	return lesson, d, f.requireRuleAuthority(actorID, d)
}

// switchOnRule adds the rule to a new configuration, so results before and
// after it stay separate. The caller holds ruleMu and has settled conflicts.
func (f *Factory) switchOnRule(lesson model.Lesson, actorID string) (model.Lesson, error) {
	return f.replaceRules(lesson, actorID, nil, "")
}

// replaceRules also switches off the rules this one replaces, in the same step,
// so no case meets both rules or neither.
func (f *Factory) replaceRules(lesson model.Lesson, actorID string, leaving []string, why string) (model.Lesson, error) {
	lesson, err := f.asActive(lesson)
	if err != nil {
		return lesson, err
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return lesson, err
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return lesson, err
	}
	if lesson.Kind == "" {
		lesson.Kind = model.LessonPolicy
		if lesson.Source == model.RuleDiscovered {
			lesson.Kind = model.LessonJudgment
		}
	}
	active, off := []string{}, []model.Lesson{}
	for _, id := range current.ActiveLessonIDs {
		if !contains(leaving, id) {
			active = append(active, id)
		}
	}
	for _, id := range leaving {
		other, err := f.getLesson(id)
		if err != nil {
			return lesson, err
		}
		if err := learning.Transition(&other, model.LessonPaused); err != nil {
			return lesson, f.refuse("Rules", err.Error())
		}
		other.Learned = false
		markPaused(&other, actorID, why)
		off = append(off, other)
	}
	cfg := f.newConfiguration(d, &current, appendUnique(active, lesson.ID))
	lesson.ActivatedBy, lesson.ConfigurationID, lesson.WaitReason = actorID, cfg.ID, ""
	d.CurrentConfigurationID = cfg.ID
	if err := f.Store.ActivateConfiguration(d, lesson, cfg, off...); err != nil {
		return lesson, err
	}
	for _, id := range leaving {
		f.flagPaused(id, cfg.ID, "a rule it followed was paused: "+why, why)
	}
	f.event("activate", map[string]any{"lesson_id": lesson.ID, "configuration_id": cfg.ID, "activated_by": actorID, "source": lesson.Source})
	return lesson, nil
}

// asActive returns the rule as it would be when on, or why it cannot go on.
func (f *Factory) asActive(lesson model.Lesson) (model.Lesson, error) {
	if lesson.State == model.LessonClosed {
		return lesson, f.refuse("Rules", "this rule was switched off for good; add it again instead")
	}
	if learning.AsksToWidenPower(lesson.Statement) {
		return lesson, f.refuse("Rules", "a rule cannot widen access or skip safeguards")
	}
	next := map[model.LessonState]model.LessonState{
		model.LessonCaptured: model.LessonUnderstood, model.LessonUnderstood: model.LessonUnderAssessment,
		model.LessonOnTrial: model.LessonUnderAssessment, model.LessonHeld: model.LessonUnderAssessment,
		model.LessonUnderAssessment: model.LessonActive, model.LessonPaused: model.LessonActive,
	}
	for lesson.State != model.LessonActive {
		if err := learning.Transition(&lesson, next[lesson.State]); err != nil {
			return lesson, f.refuse("Rules", err.Error())
		}
	}
	return lesson, nil
}

// ruleConflict finds a rule that is on and says something else about the same
// cases, leaving out the ones that are about to go off.
func (f *Factory) ruleConflict(lesson model.Lesson, leaving ...string) (model.Lesson, bool) {
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return model.Lesson{}, false
	}
	active := []model.Lesson{}
	for _, other := range f.activeRules(d) {
		if !contains(leaving, other.ID) {
			active = append(active, other)
		}
	}
	for _, other := range active {
		if other.ID != lesson.ID && (contains(lesson.ConflictsWith, other.ID) || contains(other.ConflictsWith, lesson.ID)) {
			return other, true
		}
	}
	if found := learning.FindConflicts(lesson, active); len(found) > 0 {
		return found[0], true
	}
	return model.Lesson{}, false
}

// holdForConflict leaves both rules as they are until a person chooses, or the
// reviewing agent in a domain where agents decide.
func (f *Factory) holdForConflict(lesson, other model.Lesson) (model.Lesson, error) {
	lesson.WaitReason = "it contradicts a rule that is on: " + other.Statement
	lesson.ConflictsWith = appendUnique(lesson.ConflictsWith, other.ID)
	lesson.RelatedLessonIDs = appendUnique(lesson.RelatedLessonIDs, other.ID)
	if err := f.save("lesson", lesson.ID, lesson); err != nil {
		return lesson, err
	}
	if d, err := f.getDomain(lesson.DomainID); err != nil || !f.agentsReview(d) {
		f.recordLessonConflict(lesson, other)
	}
	return lesson, nil
}

// settleRules acts on a person's choice between two rules: the losing rule goes
// off and the winner goes on. It refuses before it changes either one.
func (f *Factory) settleRules(conflict map[string]any, winnerID, actorID, reason string) error {
	left, right := asString(conflict["id"]), asString(conflict["other_id"])
	if left == "" || right == "" || (winnerID != left && winnerID != right) {
		return nil
	}
	loserID := left
	if winnerID == left {
		loserID = right
	}
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	winner, err := f.getLesson(winnerID)
	if err != nil {
		return err
	}
	loser, err := f.getLesson(loserID)
	if err != nil {
		return err
	}
	d, err := f.getDomain(winner.DomainID)
	if err != nil {
		return err
	}
	// Lessons with no source keep the older flow, where activation is its own step.
	if winner.About == "" || loser.About == "" {
		return nil
	}
	if !f.canSetRules(actorID, d) {
		return f.refuse("Rules", "a rule needs someone who can set policy for this domain")
	}
	if winner.State != model.LessonActive {
		if _, err := f.asActive(winner); err != nil {
			return err
		}
		if other, clash := f.ruleConflict(winner, loserID); clash {
			return f.refuse("Rules", "it also contradicts another rule that is on: "+other.Statement+". Pause that rule first")
		}
	}
	// Agents may not replace what a person chose.
	winner.PolicyConfirmedBy = first(actorID, "local")
	winner.OverrideReason = first(strings.TrimSpace(reason), winner.OverrideReason)
	why := "a person chose another rule over it: " + winner.Statement
	leaving := []string{}
	if loser.State == model.LessonActive {
		if winner.State == model.LessonActive {
			if _, err := f.pauseLessonAs(loserID, actorID, why); err != nil {
				return err
			}
		} else {
			leaving = append(leaving, loserID)
		}
	} else if loser.State != model.LessonClosed && loser.State != model.LessonPaused {
		loser.State, loser.WaitReason = model.LessonClosed, ""
		if err := f.save("lesson", loser.ID, loser); err != nil {
			return err
		}
	}
	if winner.State == model.LessonActive {
		return f.save("lesson", winner.ID, winner)
	}
	_, err = f.replaceRules(winner, actorID, leaving, why)
	return err
}

// ruleVerdict compares cases only the rule got right with cases only its
// absence got right. The rest say nothing about it. Trying many rules makes a
// lucky one likelier, so helpAlpha may be stricter; harm never gets harder to see.
func ruleVerdict(fixed, broken, compared int, helpAlpha float64) string {
	switch {
	case signTest(fixed, broken) <= helpAlpha:
		return model.RuleHelpful
	case signTest(broken, fixed) <= ruleAlpha:
		return model.RuleHarmful
	case compared >= ruleMinNeutral:
		return model.RuleNeutral
	default:
		return model.RuleTooEarly
	}
}

// signTest is the chance of at least this many wins if each were a coin toss.
func signTest(wins, losses int) float64 {
	n := wins + losses
	if n == 0 {
		return 1
	}
	p, choose := 0.0, 1.0
	for k := 0; k <= n; k++ {
		if k > 0 {
			choose = choose * float64(n-k+1) / float64(k)
		}
		if k >= wins {
			p += choose
		}
	}
	return p / math.Pow(2, float64(n))
}

// measureRule answers the same settled cases with and without one rule, in
// throwaway factories. Of several runs it keeps the least favorable.
func (f *Factory) measureRule(ctx context.Context, d model.Domain, rule model.Lesson, cases []LabeledCase, runs int, alpha float64) (model.RuleImpact, error) {
	ctx = withPictures(ctx)
	impact := model.RuleImpact{Verdict: model.RuleTooEarly, Runs: runs, MeasuredAt: f.Clock.NowISO()}
	if len(cases) > ruleMaxCases {
		cases = cases[len(cases)-ruleMaxCases:]
	}
	if len(cases) == 0 {
		return impact, nil
	}
	// The domain pays for its own tests, so its spending limit stops them.
	reservation, err := f.ReserveBudget(d.ID, 0.01)
	if err != nil {
		return impact, err
	}
	var others []model.Lesson
	for _, lesson := range f.activeRules(d) {
		if lesson.ID != rule.ID {
			others = append(others, lesson)
		}
	}
	cost := 0.0
	for run := 0; run < runs; run++ {
		var with, without model.SwarmScore
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			without = f.scoreRules(ctx, d, others, cases)
		}()
		with = f.scoreRules(ctx, d, append(append([]model.Lesson{}, others...), rule), cases)
		wg.Wait()
		cost += with.CostUSD + without.CostUSD
		one := compareScores(cases, with, without)
		if run == 0 || one.Fixed-one.Broken < impact.Fixed-impact.Broken {
			one.Runs, one.MeasuredAt = runs, impact.MeasuredAt
			impact = one
		}
		// The worst run counts, so more runs cannot make a rule pass now.
		if ruleVerdict(impact.Fixed, impact.Broken, impact.Compared, alpha) != model.RuleHelpful {
			impact.Runs = run + 1
			break
		}
	}
	impact.CostUSD = cost
	impact.Verdict = ruleVerdict(impact.Fixed, impact.Broken, impact.Compared, alpha)
	if impact.Compared == 0 {
		impact.Error = "no settled case could be answered both ways"
	}
	return impact, f.Store.SettleBudget(reservation, &cost)
}

func compareScores(cases []LabeledCase, with, without model.SwarmScore) model.RuleImpact {
	wrong := func(score model.SwarmScore) (map[string]bool, map[string]bool) {
		missed, failed := map[string]bool{}, map[string]bool{}
		for _, miss := range score.Misses {
			missed[miss.CaseID] = true
			failed[miss.CaseID] = failed[miss.CaseID] || miss.Error != ""
		}
		return missed, failed
	}
	missedWith, failedWith := wrong(with)
	missedWithout, failedWithout := wrong(without)
	out := model.RuleImpact{}
	for _, item := range cases {
		// A dropped connection says nothing about the rule.
		if failedWith[item.ID] || failedWithout[item.ID] {
			continue
		}
		out.Compared++
		rightWith, rightWithout := !missedWith[item.ID], !missedWithout[item.ID]
		if rightWith {
			out.RightWith++
		}
		if rightWithout {
			out.RightWithout++
		}
		if rightWith && !rightWithout {
			out.Fixed++
		}
		if rightWithout && !rightWith {
			out.Broken++
			if len(out.BrokenCases) < 10 {
				out.BrokenCases = append(out.BrokenCases, item.ID)
			}
		}
	}
	return out
}

// scoreRules answers cases with the domain as it runs now and exactly these rules.
func (f *Factory) scoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []LabeledCase) model.SwarmScore {
	// The mistakes made here teach the factory, and the web may hold the answers.
	d.WebSearch.Enabled = false
	return f.scoreCases(ctx, d.ID, cases, d.TeamMode == model.TeamSpecialists, func() (*Factory, func(), error) {
		scratch, cleanup, err := f.scratchEvalFactory(d, "live")
		if err != nil {
			return nil, nil, err
		}
		if err := scratch.installRules(d.ID, rules); err != nil {
			cleanup()
			return nil, nil, err
		}
		return scratch, cleanup, nil
	})
}

// installRules makes these the only rules of a throwaway factory's domain.
func (f *Factory) installRules(domainID string, rules []model.Lesson) error {
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return err
	}
	active := []string{}
	for _, rule := range rules {
		rule.DomainID, rule.State = domainID, model.LessonActive
		if err := f.save("lesson", rule.ID, rule); err != nil {
			return err
		}
		active = append(active, rule.ID)
	}
	current.ActiveLessonIDs = active
	return f.save("configuration", current.ID, current)
}

// CaseDomain returns the domain a case belongs to.
func (f *Factory) CaseDomain(caseID string) (string, error) {
	c, err := f.getCase(caseID)
	return c.DomainID, err
}

// ChooseRule settles an open conflict in favor of one rule.
func (f *Factory) ChooseRule(ruleID, actorID, reason string) (model.Rule, error) {
	rows, err := f.listKind("conflict")
	if err != nil {
		return model.Rule{}, err
	}
	for _, raw := range rows {
		if asString(raw["status"]) != "open" || (asString(raw["id"]) != ruleID && asString(raw["other_id"]) != ruleID) {
			continue
		}
		if _, err := f.SettleConflict(asString(raw["id"]), actorID, ruleID, reason); err != nil {
			return model.Rule{}, err
		}
		lesson, err := f.getLesson(ruleID)
		return f.ruleView(lesson), err
	}
	return f.chooseUnasked(ruleID, actorID, reason)
}

// chooseUnasked lets a person choose where agents decide. Nobody was asked
// there, so the two rules have no conflict on record yet.
func (f *Factory) chooseUnasked(ruleID, actorID, reason string) (model.Rule, error) {
	chosen, d, err := f.ruleForChange(ruleID, actorID)
	if err != nil {
		return model.Rule{}, err
	}
	rules, err := f.domainRules(d.ID)
	if err != nil {
		return model.Rule{}, err
	}
	for _, rule := range rules {
		// A rule an agent refused can still be chosen, but it asks no question.
		if state := ruleState(rule); state != model.RuleWaiting && (state != model.RulePaused || rule.ID != chosen.ID) {
			continue
		}
		other, clash := f.ruleConflict(rule)
		if !clash || rule.ID != chosen.ID && other.ID != chosen.ID {
			continue
		}
		pair := learning.Settle(rule, other)
		pair["id"], pair["other_id"], pair["status"] = rule.ID, other.ID, "open"
		if err := f.save("conflict", rule.ID, pair); err != nil {
			return model.Rule{}, err
		}
		if _, err := f.SettleConflict(rule.ID, actorID, chosen.ID, reason); err != nil {
			return model.Rule{}, err
		}
		chosen, err = f.getLesson(chosen.ID)
		return f.ruleView(chosen), err
	}
	return model.Rule{}, f.refuse("Rules", "this rule has no open conflict")
}

// closeConflict settles a conflict people were asked about, once the newer rule
// was decided on without them.
func (f *Factory) closeConflict(rule model.Lesson, won bool, actorID, reason string) error {
	raw, err := f.Store.Get("conflict", rule.ID)
	if err != nil || raw == nil || asString(raw["status"]) != "open" {
		return err
	}
	raw["winner"] = raw["other_id"]
	if won {
		raw["winner"] = rule.ID
	}
	raw["ask_people"], raw["settled_by"], raw["settle_reason"], raw["status"] = false, actorID, reason, "settled"
	return f.save("conflict", rule.ID, raw)
}

// LocalOwner is the person at this computer's command line. Whoever can run
// commands here already controls the factory's files.
func (f *Factory) LocalOwner() (string, error) {
	owner := model.Person{ID: "local", Name: "the owner", Authorities: []string{"owner"}}
	if existing, err := f.person(owner.ID); err == nil {
		return existing.ID, nil
	}
	if err := f.save("person", owner.ID, owner); err != nil {
		return "", err
	}
	f.mu.Lock()
	f.People[owner.ID] = owner
	f.mu.Unlock()
	return owner.ID, nil
}
