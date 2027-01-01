package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	// newCasesBeforeRecheck is how many newly settled cases make it worth
	// looking for rules, and measuring the ones that are on, again.
	newCasesBeforeRecheck = 10
	maxDiscoveredRules    = 3
	// maxRuleReadings is how often a failing model is asked to read one feedback.
	maxRuleReadings = 3
	learnEvery      = 15 * time.Minute
)

// consequential is a second lock beside the model's own reading. A discovered
// rule that mentions any of these waits for a person.
var consequential = regexp.MustCompile(`(?i)\b(money|pay|pays|paid|payments?|prices?|pricing|costs?|fees?|refunds?|credits?|discounts?|budgets?|spend|spending|permissions?|access|authori[sz]\w*|approv\w*|customers?|clients?|consumers?)\b|[$€£]`)

var errRuleBudget = errors.New("the domain's spending limit stops rule learning")

type ruleReading struct {
	IsRule        bool
	Statement     string
	About         string
	Affects       string
	ConflictsWith []string
	FindingID     string
}

func (f *Factory) stewardLive() bool {
	return f.ProviderFor(providers.RoleSteward).Name() != "offline"
}

// awaitRule marks feedback whose words may hold a rule. LearnRules reads it.
func (f *Factory) awaitRule(fb model.Feedback) model.Feedback {
	if f.stewardLive() && strings.TrimSpace(fb.OriginalWords) != "" {
		fb.RuleStatus = rulePending
	}
	return fb
}

// LearnRules reads new feedback for rules, looks for rules the factory can
// discover by itself, and measures them on settled cases. It switches on the
// ones that may go on without a person and says why the others wait. Without
// discover it looks for new rules only when enough cases have settled since.
func (f *Factory) LearnRules(ctx context.Context, domainID, actorID string, discover bool) (model.RuleReport, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.RuleReport{}, err
	}
	if err := f.requireRuleAuthority(actorID, d); err != nil {
		return model.RuleReport{}, err
	}
	if !f.stewardLive() {
		return model.RuleReport{}, f.refuse("Rules", "the steward needs a model; connect a provider first")
	}
	return f.learnRules(ctx, domainID, discover)
}

func (f *Factory) learnRules(ctx context.Context, domainID string, discover bool) (model.RuleReport, error) {
	f.learnMu.Lock()
	defer f.learnMu.Unlock()
	report := model.RuleReport{DomainID: domainID, Added: []model.Rule{}, SwitchedOn: []model.Rule{}, Waiting: []model.Rule{}, Paused: []model.Rule{}}
	d, err := f.getDomain(domainID)
	if err != nil {
		return report, err
	}
	if err := f.rulesFromFeedback(ctx, d, &report); err != nil {
		return report, err
	}
	design, err := f.domainCases(domainID)
	if err != nil {
		return report, err
	}
	total := len(design.Practice) + len(design.HeldOut)
	recheck := total >= design.RulesCheckedAt+newCasesBeforeRecheck
	complete := recheck
	if discover || recheck {
		if err := f.discoverRules(ctx, d, design, &report); err != nil {
			report.Notes = append(report.Notes, "looking for new rules stopped: "+err.Error())
			complete = false
		}
	}
	failed := map[string]bool{}
	// Rules that nobody could compare are reviewed before they are tested, and
	// tested rules that need approval after.
	if err := f.reviewRules(ctx, d, failed, recheck, &report); err != nil {
		return report, err
	}
	tested, err := f.testRules(ctx, d, design, recheck, &report)
	if err != nil {
		return report, err
	}
	// Only a full round that finished counts. Otherwise asking often, or a spent
	// budget, would put off the next test of the rules that have a result.
	if complete && tested {
		if _, err := f.changeDesign(domainID, func(saved *swarmDesign) { saved.RulesCheckedAt = total }); err != nil {
			return report, err
		}
	}
	if err := f.reviewRules(ctx, d, failed, recheck, &report); err != nil {
		return report, err
	}
	still := []model.Rule{}
	for _, rule := range report.Waiting {
		if now, err := f.getLesson(rule.ID); err == nil && ruleState(now) == model.RuleWaiting {
			still = append(still, rule)
		}
	}
	report.Waiting = still
	return report, f.shapeTeam(ctx, domainID, &report)
}

// domainCases returns the settled cases of a domain. Each keeps the side it
// was first put on: practice cases may suggest rules, held-back cases test them.
func (f *Factory) domainCases(domainID string) (swarmDesign, error) {
	f.designMu.Lock()
	defer f.designMu.Unlock()
	raw, err := f.Store.Get("swarm_design", domainID)
	if err != nil {
		return swarmDesign{}, err
	}
	design := swarmDesign{DomainID: domainID}
	if raw != nil {
		if design, err = decode[swarmDesign](raw); err != nil {
			return design, err
		}
	}
	settled, seen, err := f.settledCases(domainID, design.SeenCases)
	if err != nil || len(settled) == 0 {
		return design, err
	}
	known := len(design.Practice)
	design.Practice, design.HeldOut = extendSplit(design.Practice, design.HeldOut, settled)
	design.Unseen = hideCases(design.Practice, design.Unseen, known)
	design.SeenCases, design.UpdatedAt = seen, f.Clock.NowISO()
	return design, f.save("swarm_design", domainID, design)
}

func (f *Factory) feedbackDomain(fb model.Feedback) string {
	if fb.CaseID != "" {
		if c, err := f.getCase(fb.CaseID); err == nil {
			return c.DomainID
		}
	}
	return asString(fb.LookingAt["domain_id"])
}

func (f *Factory) pendingFeedback() ([]model.Feedback, error) {
	rows, err := f.findField("feedback", "rule_status", rulePending)
	if err != nil {
		return nil, err
	}
	var out []model.Feedback
	for _, raw := range rows {
		fb, err := decode[model.Feedback](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, fb)
	}
	return out, nil
}

// rulesFromFeedback turns what people said about results into candidate rules.
func (f *Factory) rulesFromFeedback(ctx context.Context, d model.Domain, report *model.RuleReport) error {
	pending, err := f.pendingFeedback()
	if err != nil {
		return err
	}
	for _, fb := range pending {
		if f.feedbackDomain(fb) != d.ID {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		brief := map[string]any{"feedback": fb.OriginalWords}
		if fb.CaseID != "" {
			f.describeCase(fb, brief)
		}
		known := f.rulesInPlay(d)
		reading, err := f.readRule(ctx, d, brief, known)
		if errors.Is(err, errRuleBudget) {
			report.Notes = append(report.Notes, "feedback waits to be read: "+err.Error())
			return nil
		}
		if err != nil {
			fb.RuleAttempts++
			if fb.RuleAttempts >= maxRuleReadings {
				fb.RuleStatus = "unread"
			}
			report.Notes = append(report.Notes, "feedback "+fb.ID+" could not be read: "+err.Error())
			if err := f.save("feedback", fb.ID, fb); err != nil {
				return err
			}
			continue
		}
		fb.RuleStatus = "no_rule"
		if reading.IsRule && !learning.AsksToWidenPower(reading.Statement) {
			lesson := f.newRule(d.ID, reading.Statement, model.RuleFeedback)
			lesson.SourceActorID, lesson.OriginFeedbackID, lesson.OriginCaseID = fb.SpeakerID, fb.ID, fb.CaseID
			lesson.About, lesson.Affects, lesson.ConflictsWith = reading.About, reading.Affects, reading.ConflictsWith
			if err := f.keepRead(lesson, known, report); err != nil {
				return err
			}
			fb.RuleStatus, fb.RuleID = "rule", lesson.ID
		}
		if err := f.save("feedback", fb.ID, fb); err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) describeCase(fb model.Feedback, brief map[string]any) {
	c, err := f.getCase(fb.CaseID)
	if err != nil {
		return
	}
	if facts, err := f.SnapshotFacts(c.SnapshotID); err == nil {
		item := LabeledCase{}
		for _, fact := range facts {
			item.Evidence = append(item.Evidence, InlineEvidence{Name: fact.Name, Status: fact.Status, Value: fact.Value})
		}
		brief["case"] = caseInput(item)
	}
	if prop, err := f.getProposal(first(fb.ProposalID, c.ProposalID)); err == nil && !f.readTheWeb(c) {
		brief["factory_answer"], brief["factory_reasons"] = prop.Answer, prop.Reasons
	}
	if truth, ok := f.groundTruth(c, AssessOptions{}); ok {
		brief["right_answer"] = truth
	}
}

func ruleBrief(d model.Domain, known []model.Lesson, extra map[string]any) map[string]any {
	rules := []map[string]any{}
	for _, rule := range known {
		rules = append(rules, map[string]any{"id": rule.ID, "statement": rule.Statement})
	}
	brief := map[string]any{"goal": d.Goal, "instructions": d.Skill, "allowed_answers": d.AllowedAnswers, "rules_already_on": rules}
	if domainHasFields(d) {
		brief["answer_fields"] = answerFieldDocs(d)
	}
	for key, value := range extra {
		brief[key] = value
	}
	return brief
}

func (f *Factory) askForRules(ctx context.Context, d model.Domain, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return f.askAboutRules(ctx, d, providers.RoleSteward, purpose, extra, known)
}

func (f *Factory) askAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	// Rules given with a goal are read before the domain, and its limit, exist.
	reservation := ""
	if d.ID != "" {
		var err error
		if reservation, err = f.ReserveBudget(d.ID, 0.01); err != nil {
			return nil, fmt.Errorf("%w: %v", errRuleBudget, err)
		}
	}
	provider := f.ProviderFor(role)
	resp, err := paidByBuild(ctx, provider, stewardCalls).Complete(ctx, providers.Request{
		Purpose: purpose, Snapshot: asMap(redact.Value(canonicalReport(ruleBrief(d, known, extra)))), MaxTokens: 8000,
	})
	f.recordModelCall(d.ID, role, provider, resp)
	if d.ID != "" {
		if settleErr := f.settleModelCall(d, role, reservation, 0, resp.Usage, err != nil); settleErr != nil {
			return nil, settleErr
		}
	}
	if err != nil {
		return nil, fmt.Errorf("the %s model call failed: %w", role, err)
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if resp.Failed || parsed == nil {
		return nil, fmt.Errorf("the %s's reply was not a JSON object", role)
	}
	return parsed, nil
}

func (f *Factory) readRule(ctx context.Context, d model.Domain, extra map[string]any, known []model.Lesson) (ruleReading, error) {
	parsed, err := f.askForRules(ctx, d, providers.PurposeReadRule, extra, known)
	if err != nil {
		return ruleReading{}, err
	}
	return parseRuleReading(known, parsed), nil
}

// parseRuleReading keeps only known values. Anything unclear about what a rule
// affects counts as something a person must see.
func parseRuleReading(known []model.Lesson, parsed map[string]any) ruleReading {
	out := ruleReading{Statement: strings.TrimSpace(asString(parsed["statement"])), About: "answers", Affects: "unclear", FindingID: asString(parsed["finding_id"])}
	isRule, _ := parsed["is_rule"].(bool)
	out.IsRule = isRule && out.Statement != ""
	if strings.EqualFold(asString(parsed["about"]), model.RuleAboutTeam) {
		out.About = model.RuleAboutTeam
	}
	switch affects := strings.ToLower(strings.TrimSpace(asString(parsed["affects"]))); affects {
	case "none", "money", "permissions", "customers":
		out.Affects = affects
	}
	for _, rule := range known {
		if contains(stringSlice(parsed["conflicts_with"]), rule.ID) {
			out.ConflictsWith = append(out.ConflictsWith, rule.ID)
		}
	}
	return out
}

// discoverRules asks the steward what general rule would fix the domain's
// mistakes on practice cases, or follows from a confirmed finding.
func (f *Factory) discoverRules(ctx context.Context, d model.Domain, design swarmDesign, report *model.RuleReport) error {
	extra := map[string]any{"max_rules": maxDiscoveredRules}
	known, err := f.domainRules(d.ID)
	if err != nil {
		return err
	}
	findings, untrusted, err := f.unusedFindings(d.ID, known)
	if err != nil {
		return err
	}
	if len(design.Practice) > 0 {
		reservation, err := f.ReserveBudget(d.ID, 0.01)
		if err != nil {
			return err
		}
		practice := usable(design.Practice, design.Checks)
		if len(practice) > ruleMaxCases {
			practice = practice[len(practice)-ruleMaxCases:]
		}
		score := f.scoreRules(ctx, d, f.activeRules(d), practice)
		if err := f.Store.SettleBudget(reservation, &score.CostUSD); err != nil {
			return err
		}
		wrong := map[string]bool{}
		mistakes := []model.SwarmMiss{}
		for _, miss := range score.Misses {
			wrong[miss.CaseID] = true
			if miss.Error == "" {
				mistakes = append(mistakes, miss)
			}
		}
		if len(mistakes) > 0 {
			extra["mistakes"] = trimMisses(mistakes)
			right := []map[string]any{}
			for _, item := range practice {
				if !wrong[item.ID] && len(right) < maxStewardExamples/2 {
					right = append(right, map[string]any{"input": caseInput(item), "answer": item.Expected})
				}
			}
			extra["cases_already_right"] = right
		}
	}
	if len(findings) > 0 {
		extra["confirmed_findings"] = findings
	}
	if extra["mistakes"] == nil && len(findings) == 0 {
		return nil
	}
	inPlay := f.rulesInPlay(d)
	parsed, err := f.askForRules(ctx, d, providers.PurposeFindRules, extra, inPlay)
	if err != nil {
		return err
	}
	said := map[string]bool{}
	for _, rule := range known {
		said[strings.ToLower(rule.Statement)] = true
	}
	added := 0
	var kept []model.Lesson
	for _, item := range anySlice(parsed["rules"]) {
		fields := asMap(item)
		if fields == nil || added == maxDiscoveredRules {
			continue
		}
		fields["is_rule"] = true
		reading := parseRuleReading(inPlay, fields)
		if !reading.IsRule || reading.About == model.RuleAboutTeam || said[strings.ToLower(reading.Statement)] || learning.AsksToWidenPower(reading.Statement) {
			continue
		}
		said[strings.ToLower(reading.Statement)] = true
		added++
		lesson := f.newRule(d.ID, reading.Statement, model.RuleDiscovered)
		lesson.Affects, lesson.ConflictsWith = reading.Affects, reading.ConflictsWith
		if outside, ok := untrusted[reading.FindingID]; ok {
			lesson.SourceFindingID, lesson.UntrustedSource = reading.FindingID, outside
		} else {
			// A rule that names no known finding could rest on an outside one.
			for _, outside := range untrusted {
				lesson.UntrustedSource = lesson.UntrustedSource || outside
			}
		}
		if len(kept) > 0 {
			// The steward wrote these together, before the earlier ones had an ID to name.
			if again, err := f.readRule(ctx, d, map[string]any{"rule": lesson.Statement}, kept); err != nil {
				lesson.WaitReason = "it could not be compared with the other rules"
			} else {
				lesson.ConflictsWith = append(lesson.ConflictsWith, again.ConflictsWith...)
			}
		}
		if err := f.keepRead(lesson, append(append([]model.Lesson{}, inPlay...), kept...), report); err != nil {
			return err
		}
		kept = append(kept, lesson)
	}
	return nil
}

// unusedFindings lists confirmed findings no rule came from yet, and whether
// each was submitted from outside.
func (f *Factory) unusedFindings(domainID string, known []model.Lesson) ([]map[string]any, map[string]bool, error) {
	views, err := f.ListPatternReviews(domainID, "supports", "", 0)
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	for _, rule := range known {
		used[rule.SourceFindingID] = true
	}
	var out []map[string]any
	untrusted := map[string]bool{}
	for _, view := range views {
		if view.LessonID != "" || used[view.ID] || view.Status == model.FindingRejected || len(out) == maxStewardMisses {
			continue
		}
		untrusted[view.ID] = view.Untrusted
		out = append(out, map[string]any{"id": view.ID, "finding": view.Statement, "where": view.Slice})
	}
	return out, untrusted, nil
}

// testRules measures new rules and decides which go on. On a recheck it also
// measures the rules that are on, and pauses a harmful one. It says whether it
// could finish.
func (f *Factory) testRules(ctx context.Context, d model.Domain, design swarmDesign, recheck bool, report *model.RuleReport) (bool, error) {
	rules, err := f.domainRules(d.ID)
	if err != nil {
		return false, err
	}
	discovered := 0
	for _, rule := range rules {
		if rule.Source == model.RuleDiscovered && rule.About != "" && rule.State != model.LessonClosed {
			discovered++
		}
	}
	for _, rule := range rules {
		isNew := ruleState(rule) == model.RuleTesting
		isOn := rule.State == model.LessonActive && rule.About != "" && rule.About != model.RuleAboutTeam
		if d, err = f.getDomain(d.ID); err != nil {
			return false, err
		}
		if !isNew && !isOn || !recheck && rule.Impact != nil && (isOn || agentsDecide(d) && rule.Impact.Error == "") {
			// A new rule with a result stays in testing until there are more cases.
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		cases, runs, alpha := casesFor(rule, design), 1, ruleAlpha
		if rule.Source == model.RuleDiscovered {
			// The mistakes on practice cases suggested the rule, so only held-back
			// cases can test it, and every rule tried makes a lucky one likelier.
			runs, alpha = ruleDiscoveryRuns, ruleAlpha/float64(discovered)
		}
		if rule.About == model.RuleAboutTeam {
			// Who works on a case is tested with the whole team design.
			cases = nil
		}
		impact, err := f.measureRule(ctx, d, rule, cases, runs, alpha)
		if err != nil {
			report.Notes = append(report.Notes, "testing rules stopped: "+err.Error())
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err := f.applyImpact(rule, impact, report); err != nil {
			return false, err
		}
	}
	return true, nil
}

func casesFor(rule model.Lesson, design swarmDesign) []LabeledCase {
	pool := usable(design.HeldOut, design.Checks)
	if rule.Source != model.RuleDiscovered {
		pool = append(usable(design.Practice, design.Checks), pool...)
	}
	out := pool[:0]
	for _, item := range pool {
		// The case a rule came from cannot also be its evidence.
		if rule.OriginCaseID == "" || item.ID != rule.OriginCaseID {
			out = append(out, item)
		}
	}
	return out
}

// applyImpact stores the measurement and moves the rule: on, waiting, or paused.
func (f *Factory) applyImpact(measured model.Lesson, impact model.RuleImpact, report *model.RuleReport) error {
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	// Read it again: a person may have changed it while it was measured.
	rule, err := f.getLesson(measured.ID)
	if err != nil || !sameRule(rule, measured) {
		return err
	}
	wasNew := ruleState(rule) == model.RuleTesting
	rule.Impact = &impact
	if err := f.save("lesson", rule.ID, rule); err != nil {
		return err
	}
	if rule.State == model.LessonActive {
		if impact.Verdict != model.RuleHarmful {
			return nil
		}
		why := fmt.Sprintf("it made %d settled cases wrong and %d right", impact.Broken, impact.Fixed)
		if d, err := f.getDomain(rule.DomainID); err != nil {
			return err
		} else if agentsDecide(d) && rule.OverrideReason != "" || !agentsDecide(d) && rule.Source == model.RuleSupplied {
			// A person wants it on, so the factory reports it and leaves it on.
			title := "A supplied rule looks harmful"
			if rule.Source != model.RuleSupplied {
				title = "A rule you kept on looks harmful"
			}
			f.tellOwner(rule, title, why)
			return nil
		}
		if _, err := f.pauseLessonAs(rule.ID, ruleActor, why); err != nil {
			return err
		}
		if rule, err = f.getLesson(rule.ID); err != nil {
			return err
		}
		f.tellOwner(rule, "A harmful rule was paused", why)
		report.Paused = append(report.Paused, f.ruleView(rule))
		return nil
	}
	if !wasNew {
		return nil
	}
	d, err := f.getDomain(rule.DomainID)
	if err != nil {
		return err
	}
	if agentsDecide(d) && testsAgainst(rule, d, impact) != "" {
		return nil
	}
	if other, clash := f.ruleConflict(rule); clash {
		if rule, err = f.holdForConflict(rule, other); err != nil {
			return err
		}
		report.Waiting = append(report.Waiting, f.ruleView(rule))
		return nil
	}
	actor := ruleActor
	if rule.Source == model.RuleFeedback {
		actor = rule.SourceActorID
	}
	if why := f.whyRuleWaits(rule, d, impact); why != "" {
		rule.WaitReason = why
		if err := f.save("lesson", rule.ID, rule); err != nil {
			return err
		}
		f.askOwner(rule)
		report.Waiting = append(report.Waiting, f.ruleView(rule))
		return nil
	}
	if rule, err = f.switchOnRule(rule, actor); err != nil {
		return err
	}
	report.SwitchedOn = append(report.SwitchedOn, f.ruleView(rule))
	return nil
}

// whyRuleWaits returns why a new rule needs approval, or nothing when it may go on.
func (f *Factory) whyRuleWaits(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	reviewed := agentsDecide(d) && rule.Review != nil && rule.Review.Approved
	outside, touches := "", mayTouchPeople(rule)
	switch {
	case reviewed || rule.Source == model.RuleSupplied && f.canSetRules(rule.SourceActorID, d):
	case rule.Source != model.RuleDiscovered && !f.canSetRules(rule.SourceActorID, d):
		return "someone who can set policy has to approve what this person said"
	case rule.UntrustedSource:
		outside = "it rests on a finding from outside the factory"
	case rule.Source == model.RuleDiscovered && touches == "" && !strings.EqualFold(d.Risk, "low"):
		outside = "this domain is not marked low risk"
	default:
		// The steward wrote this wording, so nobody has approved it yet.
		outside = touches
	}
	return first(outside, testsAgainst(rule, d, impact))
}

// testsAgainst says what the test results hold against a new rule.
func testsAgainst(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	switch {
	case rule.Source != model.RuleSupplied && impact.Error != "":
		return "it could not be tested: " + impact.Error
	case rule.Source != model.RuleDiscovered && impact.Broken > impact.Fixed:
		return fmt.Sprintf("it makes %d settled cases wrong and %d right", impact.Broken, impact.Fixed)
	case rule.Source != model.RuleDiscovered:
		return ""
	case impact.Verdict == model.RuleTooEarly:
		return fmt.Sprintf("too few settled cases to tell if it helps: %d fixed and %d broken out of %d", impact.Fixed, impact.Broken, impact.Compared)
	case impact.Verdict != model.RuleHelpful:
		return fmt.Sprintf("it did not help: %d settled cases fixed and %d broken out of %d", impact.Fixed, impact.Broken, impact.Compared)
	case float64(impact.Broken) > d.HMax*float64(impact.Compared):
		return "it breaks more settled cases than this domain's harm limit allows"
	}
	return ""
}

// mayTouchPeople says how a rule could reach money, permissions or customers.
func mayTouchPeople(rule model.Lesson) string {
	switch {
	case rule.Affects == "money" || rule.Affects == "permissions" || rule.Affects == "customers":
		return "it affects " + rule.Affects
	case rule.Affects != "none" || consequential.MatchString(rule.Statement):
		return "it may affect money, permissions or customers"
	}
	return ""
}

func (f *Factory) tellOwner(rule model.Lesson, title, why string) {
	note := model.OwnerNotification{
		ID: ids.New("ntf"), DomainID: rule.DomainID, Kind: "rule", Title: title,
		Body: rule.Statement + " (" + f.ruleRef(rule).From + "): " + why + ".", RefID: rule.ID,
		Payload: map[string]any{"rule_id": rule.ID, "source": rule.Source}, CreatedAt: f.Clock.NowISO(),
	}
	_ = f.save("owner_notification", note.ID, note)
	f.event("owner_notification", map[string]any{"id": note.ID, "kind": note.Kind, "lesson_id": rule.ID})
}

// shapeTeam redesigns a steward-built team once when a rule about the team goes on.
func (f *Factory) shapeTeam(ctx context.Context, domainID string, report *model.RuleReport) error {
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	design, err := f.loadDesign(domainID)
	if err != nil || design.Draft.Skill == "" || len(newTeamRules(f.activeRules(d), design.TeamRules)) == 0 {
		return err
	}
	build, err := f.ImproveSwarm(ctx, domainID, "local")
	if err != nil {
		return err
	}
	report.Notes = append(report.Notes, "the steward went over the team for a new rule: "+build.Reason)
	// Remember the try, so a rule the steward could not meet is not retried forever.
	_, err = f.changeDesign(domainID, func(saved *swarmDesign) {
		for _, rule := range aboutTeam(f.activeRules(d)) {
			saved.TeamRules = appendUnique(saved.TeamRules, rule.ID)
		}
	})
	return err
}

func (f *Factory) loadDesign(domainID string) (swarmDesign, error) {
	raw, err := f.Store.Get("swarm_design", domainID)
	if err != nil || raw == nil {
		return swarmDesign{}, err
	}
	return decode[swarmDesign](raw)
}

// changeDesign changes the design as it is saved now, so nothing that was saved
// during a long step is lost.
func (f *Factory) changeDesign(domainID string, change func(*swarmDesign)) (swarmDesign, error) {
	f.designMu.Lock()
	defer f.designMu.Unlock()
	design, err := f.loadDesign(domainID)
	if err != nil {
		return design, err
	}
	design.DomainID = domainID
	change(&design)
	return design, f.save("swarm_design", domainID, design)
}

func newTeamRules(active []model.Lesson, met []string) []model.Lesson {
	var out []model.Lesson
	for _, rule := range aboutTeam(active) {
		if !contains(met, rule.ID) {
			out = append(out, rule)
		}
	}
	return out
}

// learnInBackground keeps the rules of steward-built domains current. Other
// domains learn only when someone asks, because learning costs model calls.
func (f *Factory) learnInBackground(ctx context.Context) {
	if !f.stewardLive() {
		return
	}
	pending, err := f.pendingFeedback()
	if err != nil || (len(pending) == 0 && time.Since(f.learnedAt) < learnEvery) {
		return
	}
	f.learnedAt = time.Now()
	designs, err := f.listKind("swarm_design")
	if err != nil {
		slog.Error("rule learning failed", "err", err)
		return
	}
	for _, raw := range designs {
		design, err := decode[swarmDesign](raw)
		if err != nil || design.Draft.Skill == "" || ctx.Err() != nil {
			continue
		}
		if _, err := f.learnRules(ctx, design.DomainID, false); err != nil {
			slog.Error("rule learning failed", "domain", design.DomainID, "err", err)
		}
	}
}

// StartLearning is LearnRules in the background. The rules list shows the result.
func (f *Factory) StartLearning(domainID, actorID string) error {
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	if err := f.requireRuleAuthority(actorID, d); err != nil {
		return err
	}
	if !f.stewardLive() {
		return f.refuse("Rules", "the steward needs a model; connect a provider first")
	}
	go func() {
		if _, err := f.learnRules(context.Background(), domainID, true); err != nil {
			slog.Error("rule learning failed", "domain", domainID, "err", err)
		}
	}()
	return nil
}
