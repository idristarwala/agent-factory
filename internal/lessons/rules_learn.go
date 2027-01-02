package lessons

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/steward"
)

const (
	// newCasesBeforeRecheck is how many newly settled cases make it worth
	// looking for rules, and measuring the ones that are on, again.
	newCasesBeforeRecheck = 10
	maxDiscoveredRules    = 3
	// maxRuleReadings is how often a failing model is asked to read one feedback.
	maxRuleReadings   = 3
	learnEvery        = 15 * time.Minute
	ruleDiscoveryRuns = 3
)

// consequential is a second lock beside the model's own reading. A discovered
// rule that mentions any of these waits for a person.
var consequential = regexp.MustCompile(`(?i)\b(money|pay|pays|paid|payments?|prices?|pricing|costs?|fees?|refunds?|credits?|discounts?|budgets?|spend|spending|permissions?|access|authori[sz]\w*|approv\w*|customers?|clients?|consumers?)\b|[$€£]`)

var errRuleBudget = errors.New("the domain's spending limit stops rule learning")

type RuleReading struct {
	IsRule        bool
	Statement     string
	About         string
	Affects       string
	ConflictsWith []string
	FindingID     string
}

func (s *Service) StewardLive() bool {
	return s.Host.ProviderFor(providers.RoleSteward).Name() != "offline"
}

// awaitRule marks feedback whose words may hold a rule. LearnRules reads it.
func (s *Service) AwaitRule(fb model.Feedback) model.Feedback {
	if s.StewardLive() && strings.TrimSpace(fb.OriginalWords) != "" {
		fb.RuleStatus = governance.RulePending
	}
	return fb
}

// LearnRules reads new feedback for rules, looks for rules the factory can
// discover by itself, and measures them on settled cases. It switches on the
// ones that may go on without a person and says why the others wait. Without
// discover it looks for new rules only when enough cases have settled since.
func (s *Service) LearnRules(ctx context.Context, domainID, actorID string, discover bool) (model.RuleReport, error) {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return model.RuleReport{}, err
	}
	if err := s.Host.RequireRuleAuthority(actorID, d); err != nil {
		return model.RuleReport{}, err
	}
	if !s.StewardLive() {
		return model.RuleReport{}, s.Host.Refuse("Rules", "the steward needs a model; connect a provider first")
	}
	return s.LearnRulesNow(ctx, domainID, discover)
}

func (s *Service) LearnRulesNow(ctx context.Context, domainID string, discover bool) (model.RuleReport, error) {
	s.shared().learnMu.Lock()
	defer s.shared().learnMu.Unlock()
	report := model.RuleReport{DomainID: domainID, Added: []model.Rule{}, SwitchedOn: []model.Rule{}, Waiting: []model.Rule{}, Paused: []model.Rule{}}
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return report, err
	}
	if err := s.RulesFromFeedback(ctx, d, &report); err != nil {
		return report, err
	}
	design, err := s.DomainCases(domainID)
	if err != nil {
		return report, err
	}
	total := len(design.Practice) + len(design.HeldOut) + len(design.Retired)
	recheck := total >= design.RulesCheckedAt+newCasesBeforeRecheck
	complete := recheck
	if discover || recheck {
		if err := s.DiscoverRules(ctx, d, design, &report); err != nil {
			report.Notes = append(report.Notes, "looking for new rules stopped: "+err.Error())
			complete = false
		}
	}
	failed := map[string]bool{}
	// Rules that nobody could compare are reviewed before they are tested, and
	// tested rules that need approval after.
	if err := s.Host.ReviewRules(ctx, d, failed, recheck, &report); err != nil {
		return report, err
	}
	tested, err := s.TestRules(ctx, d, design, recheck, &report)
	if err != nil {
		return report, err
	}
	// Only a full round that finished counts. Otherwise asking often, or a spent
	// budget, would put off the next test of the rules that have a result.
	if complete && tested {
		if _, err := s.ChangeDesign(domainID, func(saved *steward.Design) { saved.RulesCheckedAt = total }); err != nil {
			return report, err
		}
	}
	if err := s.Host.ReviewRules(ctx, d, failed, recheck, &report); err != nil {
		return report, err
	}
	still := []model.Rule{}
	for _, rule := range report.Waiting {
		if now, err := s.Host.GetLesson(rule.ID); err == nil && ruleState(now) == model.RuleWaiting {
			still = append(still, rule)
		}
	}
	report.Waiting = still
	return report, s.ShapeTeam(ctx, domainID, &report)
}

// DomainCases returns the settled cases of a domain. Practice cases may suggest
// rules, held-back cases test them. A practice case is never held back later.
func (s *Service) DomainCases(domainID string) (steward.Design, error) {
	s.Host.DesignMu().Lock()
	defer s.Host.DesignMu().Unlock()
	raw, err := s.Store().Get("swarm_design", domainID)
	if err != nil {
		return steward.Design{}, err
	}
	design := steward.Design{DomainID: domainID}
	if raw != nil {
		if design, err = decode[steward.Design](raw); err != nil {
			return design, err
		}
	}
	changed, err := s.refreshOutcomes(&design)
	if err != nil {
		return design, err
	}
	settled, seen, err := s.Host.SettledCases(domainID, design.SeenCases)
	if err != nil || len(settled) == 0 && !changed {
		return design, err
	}
	design.AddCases(settled)
	design.SeenCases, design.UpdatedAt = seen, s.Clock().NowISO()
	return design, s.Host.Save("swarm_design", domainID, design)
}

func (s *Service) FeedbackDomain(fb model.Feedback) string {
	if fb.CaseID != "" {
		if c, err := s.Host.GetCase(fb.CaseID); err == nil {
			return c.DomainID
		}
	}
	return asString(fb.LookingAt["domain_id"])
}

func (s *Service) PendingFeedback() ([]model.Feedback, error) {
	rows, err := s.Host.FindField("feedback", "rule_status", governance.RulePending)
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
func (s *Service) RulesFromFeedback(ctx context.Context, d model.Domain, report *model.RuleReport) error {
	pending, err := s.PendingFeedback()
	if err != nil {
		return err
	}
	for _, fb := range pending {
		if s.FeedbackDomain(fb) != d.ID {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		brief := map[string]any{"feedback": fb.OriginalWords}
		if fb.CaseID != "" {
			s.DescribeCase(fb, brief)
		}
		known := s.Host.RulesInPlay(d)
		reading, err := s.ReadRule(ctx, d, brief, known)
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
			if err := s.Host.Save("feedback", fb.ID, fb); err != nil {
				return err
			}
			continue
		}
		fb.RuleStatus = "no_rule"
		if reading.IsRule && !learning.AsksToWidenPower(reading.Statement) {
			lesson := s.Host.NewRule(d.ID, reading.Statement, model.RuleFeedback)
			lesson.SourceActorID, lesson.OriginFeedbackID, lesson.OriginCaseID = fb.SpeakerID, fb.ID, fb.CaseID
			lesson.About, lesson.Affects, lesson.ConflictsWith = reading.About, reading.Affects, reading.ConflictsWith
			if err := s.Host.KeepRead(lesson, known, report); err != nil {
				return err
			}
			fb.RuleStatus, fb.RuleID = "rule", lesson.ID
		}
		if err := s.Host.Save("feedback", fb.ID, fb); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) DescribeCase(fb model.Feedback, brief map[string]any) {
	c, err := s.Host.GetCase(fb.CaseID)
	if err != nil {
		return
	}
	if facts, err := s.Host.SnapshotFacts(c.SnapshotID); err == nil {
		item := steward.Case{}
		for _, fact := range facts {
			item.Evidence = append(item.Evidence, InlineEvidence{Name: fact.Name, Status: fact.Status, Value: fact.Value})
		}
		brief["case"] = caseInput(item)
	}
	if prop, err := s.Host.GetProposal(first(fb.ProposalID, c.ProposalID)); err == nil && !s.Host.ReadTheWeb(c) {
		brief["factory_answer"], brief["factory_reasons"] = prop.Answer, prop.Reasons
	}
	if truth, ok := s.GroundTruth(c, AssessOptions{}); ok {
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

func (s *Service) AskForRules(ctx context.Context, d model.Domain, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return s.AskAboutRules(ctx, d, providers.RoleSteward, purpose, extra, known)
}

func (s *Service) AskAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	// Rules given with a goal are read before the domain, and its limit, exist.
	reservation := ""
	if d.ID != "" {
		var err error
		if reservation, err = s.Host.ReserveBudget(d.ID, 0.01); err != nil {
			return nil, fmt.Errorf("%w: %v", errRuleBudget, err)
		}
	}
	provider := s.Host.ProviderFor(role)
	resp, err := paidByBuild(ctx, provider, stewardCalls).Complete(ctx, providers.Request{
		Purpose: purpose, Snapshot: asMap(redact.Value(canonicalReport(ruleBrief(d, known, extra)))), MaxTokens: 8000,
	})
	s.Host.RecordModelCall(d.ID, role, provider, resp)
	if d.ID != "" {
		if settleErr := s.Host.SettleModelCall(d, role, reservation, 0, resp.Usage, err != nil); settleErr != nil {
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

func (s *Service) ReadRule(ctx context.Context, d model.Domain, extra map[string]any, known []model.Lesson) (RuleReading, error) {
	statement, about, affects, findingID, isRule, conflicts, err := s.Host.Gov().ReadRule(ctx, d, extra, known)
	return RuleReading{IsRule: isRule, Statement: statement, About: about, Affects: affects, ConflictsWith: conflicts, FindingID: findingID}, err
}

// parseRuleReading keeps only known values. Anything unclear about what a rule
// affects counts as something a person must see.
func parseRuleReading(known []model.Lesson, parsed map[string]any) RuleReading {
	statement, about, affects, findingID, isRule, conflicts := governance.ParseRuleReading(known, parsed)
	return RuleReading{IsRule: isRule, Statement: statement, About: about, Affects: affects, ConflictsWith: conflicts, FindingID: findingID}
}

// discoverRules asks the steward what general rule would fix the domain's
// mistakes on practice cases, or follows from a confirmed finding.
func (s *Service) DiscoverRules(ctx context.Context, d model.Domain, design steward.Design, report *model.RuleReport) error {
	extra := map[string]any{"max_rules": maxDiscoveredRules}
	known, err := s.Host.DomainRules(d.ID)
	if err != nil {
		return err
	}
	findings, untrusted, err := s.UnusedFindings(d.ID, known)
	if err != nil {
		return err
	}
	if len(design.Practice) > 0 {
		reservation, err := s.Host.ReserveBudget(d.ID, 0.01)
		if err != nil {
			return err
		}
		practice := usable(design.Practice, design.Checks)
		if len(practice) > ruleMaxCases {
			practice = practice[len(practice)-ruleMaxCases:]
		}
		score := s.ScoreRules(ctx, d, s.Host.ActiveRules(d), practice)
		if err := s.Store().SettleBudget(reservation, &score.CostUSD); err != nil {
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
	inPlay := s.Host.RulesInPlay(d)
	parsed, err := s.AskForRules(ctx, d, providers.PurposeFindRules, extra, inPlay)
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
		lesson := s.Host.NewRule(d.ID, reading.Statement, model.RuleDiscovered)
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
			if again, err := s.ReadRule(ctx, d, map[string]any{"rule": lesson.Statement}, kept); err != nil {
				lesson.WaitReason = "it could not be compared with the other rules"
			} else {
				lesson.ConflictsWith = append(lesson.ConflictsWith, again.ConflictsWith...)
				lesson.Affects = stricterAffects(lesson.Affects, again.Affects)
			}
		}
		if err := s.Host.KeepRead(lesson, append(append([]model.Lesson{}, inPlay...), kept...), report); err != nil {
			return err
		}
		kept = append(kept, lesson)
	}
	return nil
}

// stricterAffects combines two readings of what a rule affects. A named area
// (money, permissions or customers) outranks "unclear", and "none" needs both
// readings to agree.
func stricterAffects(first, second string) string {
	if first == "none" || first == "unclear" && second != "none" {
		return second
	}
	return first
}

// unusedFindings lists confirmed findings no rule came from yet, and whether
// each was submitted from outside.
func (s *Service) UnusedFindings(domainID string, known []model.Lesson) ([]map[string]any, map[string]bool, error) {
	views, err := s.Host.ListPatternReviews(domainID, "supports", "", 0)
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
func (s *Service) TestRules(ctx context.Context, d model.Domain, design steward.Design, recheck bool, report *model.RuleReport) (bool, error) {
	rules, err := s.Host.DomainRules(d.ID)
	if err != nil {
		return false, err
	}
	discovered := discoveredRules(rules)
	for _, rule := range rules {
		isNew := ruleState(rule) == model.RuleTesting
		isOn := rule.State == model.LessonActive && rule.About != "" && rule.About != model.RuleAboutTeam
		if d, err = s.Host.GetDomain(d.ID); err != nil {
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
		impact, err := s.MeasureRule(ctx, d, rule, cases, runs, alpha)
		if err != nil {
			report.Notes = append(report.Notes, "testing rules stopped: "+err.Error())
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err := s.ApplyImpact(rule, impact, report); err != nil {
			return false, err
		}
	}
	return true, nil
}

// discoveredRules counts the rules the factory tried by itself. It is at least
// one, because the chance of a lucky rule is shared out over them.
func discoveredRules(rules []model.Lesson) int {
	n := 0
	for _, rule := range rules {
		if rule.Source == model.RuleDiscovered && rule.State != model.LessonClosed {
			n++
		}
	}
	return max(n, 1)
}

func casesFor(rule model.Lesson, design steward.Design) []steward.Case {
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
func (s *Service) ApplyImpact(measured model.Lesson, impact model.RuleImpact, report *model.RuleReport) error {
	s.RuleMu().Lock()
	defer s.RuleMu().Unlock()
	// Read it again: a person may have changed it while it was measured.
	rule, err := s.Host.GetLesson(measured.ID)
	if err != nil || !sameRule(rule, measured) {
		return err
	}
	wasNew := ruleState(rule) == model.RuleTesting
	rule.Impact = &impact
	if err := s.Host.Save("lesson", rule.ID, rule); err != nil {
		return err
	}
	if rule.State == model.LessonActive {
		if impact.Verdict != model.RuleHarmful {
			return nil
		}
		why := fmt.Sprintf("it made %d settled cases wrong and %d right", impact.Broken, impact.Fixed)
		if d, err := s.Host.GetDomain(rule.DomainID); err != nil {
			return err
		} else if agentsDecide(d) && rule.OverrideReason != "" || !agentsDecide(d) && rule.Source == model.RuleSupplied {
			// A person wants it on, so the factory reports it and leaves it on.
			title := "A supplied rule looks harmful"
			if rule.Source != model.RuleSupplied {
				title = "A rule you kept on looks harmful"
			}
			s.TellOwner(rule, title, why)
			return nil
		}
		if _, err := s.PauseLessonAs(rule.ID, governance.RuleActor, why); err != nil {
			return err
		}
		if rule, err = s.Host.GetLesson(rule.ID); err != nil {
			return err
		}
		s.TellOwner(rule, "A harmful rule was paused", why)
		report.Paused = append(report.Paused, s.Host.RuleView(rule))
		return nil
	}
	if !wasNew {
		return nil
	}
	d, err := s.Host.GetDomain(rule.DomainID)
	if err != nil {
		return err
	}
	if agentsDecide(d) && testsAgainst(rule, d, impact) != "" {
		return nil
	}
	if other, clash := s.Host.RuleConflict(rule); clash {
		if rule, err = s.Host.HoldForConflict(rule, other); err != nil {
			return err
		}
		report.Waiting = append(report.Waiting, s.Host.RuleView(rule))
		return nil
	}
	actor := governance.RuleActor
	if rule.Source == model.RuleFeedback {
		actor = rule.SourceActorID
	}
	if why := s.WhyRuleWaits(rule, d, impact); why != "" {
		rule.WaitReason = why
		if err := s.Host.Save("lesson", rule.ID, rule); err != nil {
			return err
		}
		s.Host.AskOwner(rule)
		report.Waiting = append(report.Waiting, s.Host.RuleView(rule))
		return nil
	}
	if rule, err = s.Host.SwitchOnRule(rule, actor); err != nil {
		return err
	}
	report.SwitchedOn = append(report.SwitchedOn, s.Host.RuleView(rule))
	return nil
}

// whyRuleWaits returns why a new rule needs approval, or nothing when it may go on.
func (s *Service) WhyRuleWaits(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	reviewed := agentsDecide(d) && rule.Review != nil && rule.Review.Approved
	outside, touches := "", mayTouchPeople(rule)
	switch {
	case reviewed || rule.Source == model.RuleSupplied && s.Host.CanSetRules(rule.SourceActorID, d):
	case rule.Source != model.RuleDiscovered && !s.Host.CanSetRules(rule.SourceActorID, d):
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

func (s *Service) TellOwner(rule model.Lesson, title, why string) {
	note := model.OwnerNotification{
		ID: ids.New("ntf"), DomainID: rule.DomainID, Kind: "rule", Title: title,
		Body: rule.Statement + " (" + s.Host.RuleRef(rule).From + "): " + why + ".", RefID: rule.ID,
		Payload: map[string]any{"rule_id": rule.ID, "source": rule.Source}, CreatedAt: s.Clock().NowISO(),
	}
	_ = s.Host.Save("owner_notification", note.ID, note)
	s.Host.Event("owner_notification", map[string]any{"id": note.ID, "kind": note.Kind, "lesson_id": rule.ID})
}

// shapeTeam redesigns a steward-built team once when a rule about the team goes on.
func (s *Service) ShapeTeam(ctx context.Context, domainID string, report *model.RuleReport) error {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return err
	}
	design, err := s.LoadDesign(domainID)
	if err != nil || design.Draft.Skill == "" || len(newTeamRules(s.Host.ActiveRules(d), design.TeamRules)) == 0 {
		return err
	}
	build, err := s.Host.ImproveSwarm(ctx, domainID, "local")
	if err != nil {
		return err
	}
	report.Notes = append(report.Notes, "the steward went over the team for a new rule: "+build.Reason)
	// Remember the try, so a rule the steward could not meet is not retried forever.
	_, err = s.ChangeDesign(domainID, func(saved *steward.Design) {
		for _, rule := range aboutTeam(s.Host.ActiveRules(d)) {
			saved.TeamRules = appendUnique(saved.TeamRules, rule.ID)
		}
	})
	return err
}

func (s *Service) LoadDesign(domainID string) (steward.Design, error) {
	raw, err := s.Store().Get("swarm_design", domainID)
	if err != nil || raw == nil {
		return steward.Design{}, err
	}
	return decode[steward.Design](raw)
}

// changeDesign changes the design as it is saved now, so nothing that was saved
// during a long step is lost.
func (s *Service) ChangeDesign(domainID string, change func(*steward.Design)) (steward.Design, error) {
	s.Host.DesignMu().Lock()
	defer s.Host.DesignMu().Unlock()
	design, err := s.LoadDesign(domainID)
	if err != nil {
		return design, err
	}
	design.DomainID = domainID
	change(&design)
	return design, s.Host.Save("swarm_design", domainID, design)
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
func (s *Service) LearnInBackground(ctx context.Context) {
	if !s.StewardLive() {
		return
	}
	pending, err := s.PendingFeedback()
	if err != nil {
		return
	}
	waiting := map[string]bool{}
	for _, fb := range pending {
		waiting[s.FeedbackDomain(fb)] = true
	}
	designs, err := s.Host.ListKind("swarm_design")
	if err != nil {
		slog.Error("rule learning failed", "err", err)
		return
	}
	for _, raw := range designs {
		design, err := decode[steward.Design](raw)
		if err != nil || design.Draft.Skill == "" || ctx.Err() != nil || !s.learningDue(design.DomainID, waiting[design.DomainID]) {
			continue
		}
		if _, err := s.LearnRulesNow(ctx, design.DomainID, false); err != nil {
			slog.Error("rule learning failed", "domain", design.DomainID, "err", err)
		}
	}
}

// learningDue says whether a domain may learn now, and if so starts its interval
// again. Each tenant and domain has its own interval.
func (s *Service) learningDue(domainID string, feedback bool) bool {
	key := stateKey{tenant: s.tenant(), domain: domainID}
	st := s.shared()
	st.learnedMu.Lock()
	defer st.learnedMu.Unlock()
	if !feedback && time.Since(st.learnedAt[key]) < learnEvery {
		return false
	}
	st.learnedAt[key] = time.Now()
	return true
}

// StartLearning is LearnRules in the background. The rules list shows the result.
func (s *Service) StartLearning(domainID, actorID string) error {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return err
	}
	if err := s.Host.RequireRuleAuthority(actorID, d); err != nil {
		return err
	}
	if !s.StewardLive() {
		return s.Host.Refuse("Rules", "the steward needs a model; connect a provider first")
	}
	go func() {
		if _, err := s.LearnRulesNow(obs.WithDomain(s.Host.CallContext(""), domainID), domainID, true); err != nil {
			slog.Error("rule learning failed", "domain", domainID, "err", err)
		}
	}()
	return nil
}
