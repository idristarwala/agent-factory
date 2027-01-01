package governance

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	// ruleReviewer approves or refuses rules in domains where agents decide. It
	// is never the agent that wrote the rule.
	ruleReviewer = "agent:rule-review"
	// maxFailedReviews is how often a failing model is asked about one rule
	// before the rule is left to a person.
	maxFailedReviews = 3
)

// agentsDecide says whether changes inside the domain need no person.
func agentsDecide(d model.Domain) bool {
	return DomainGovernanceMode(d) == model.GovernanceAutonomous
}

// agentsReview says whether an agent can decide about rules here now.
func (s *Service) AgentsReview(d model.Domain) bool {
	return agentsDecide(d) && s.ProviderFor(providers.RoleJudge).Name() != "offline"
}

// askOwner tells the owner that a rule waits. Where agents decide, it waits for
// the reviewer instead.
func (s *Service) AskOwner(rule model.Lesson) {
	if d, err := s.getDomain(rule.DomainID); err == nil && s.AgentsReview(d) {
		return
	}
	s.tellOwner(rule, "A rule waits for your approval", rule.WaitReason)
}

// reviewRules lets an agent decide about the rules that wait for approval. failed
// holds the rules this round could not review, which are tried in a later one.
// After maxFailedReviews a rule is tried again only when new cases have settled.
func (s *Service) ReviewRules(ctx context.Context, d model.Domain, failed map[string]bool, recheck bool, report *model.RuleReport) error {
	rules, err := s.DomainRules(d.ID)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if failed[rule.ID] || rule.About == "" || ruleState(rule) != model.RuleWaiting || !recheck && rule.Review != nil && rule.Review.Failed >= maxFailedReviews {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// The last decision may have changed which rules are on.
		if d, err = s.getDomain(d.ID); err != nil || !s.AgentsReview(d) {
			return err
		}
		if testsDecide(rule, d) {
			if err := s.applyReview(rule, d, model.RuleReview{}, nil, report); err != nil {
				return err
			}
			continue
		}
		review, replaces, err := s.reviewRule(ctx, d, rule)
		if errors.Is(err, errRuleBudget) {
			report.Notes = append(report.Notes, "rules wait to be reviewed: "+err.Error())
			return nil
		}
		if err != nil {
			report.Notes = append(report.Notes, "rule "+rule.ID+" could not be reviewed: "+err.Error())
			failed[rule.ID] = true
			if err := s.reviewFailed(rule); err != nil {
				return err
			}
			continue
		}
		if err := s.applyReview(rule, d, review, replaces, report); err != nil {
			return err
		}
	}
	return nil
}

// reviewRule asks for one decision. The reviewer sees where the rule came from
// and what the tests say, and gets every text as data.
func (s *Service) reviewRule(ctx context.Context, d model.Domain, rule model.Lesson) (model.RuleReview, []string, error) {
	active := s.ActiveRules(d)
	clashes := []map[string]any{}
	for leaving := []string{}; ; {
		other, clash := s.RuleConflict(rule, leaving...)
		if !clash {
			break
		}
		leaving = append(leaving, other.ID)
		clashes = append(clashes, map[string]any{"id": other.ID, "statement": other.Statement, "source": s.RuleRef(other).From})
	}
	var results any = "not tested yet"
	if impact := rule.Impact; impact != nil {
		results = map[string]any{"cases_compared": impact.Compared, "right_with_the_rule": impact.RightWith, "right_without_it": impact.RightWithout, "fixed": impact.Fixed, "broken": impact.Broken}
	}
	view := s.RuleView(rule)
	extra := map[string]any{
		"rule":                map[string]any{"statement": rule.Statement, "source": view.From, "about": rule.About, "affects": rule.Affects},
		"why_it_needs_a_look": rule.WaitReason, "test_results": results, "contradicts": clashes,
		"rests_on_outside_information": rule.UntrustedSource,
	}
	staying := []string{}
	for _, other := range active {
		if personHolds(other, rule) {
			staying = append(staying, other.ID)
		}
	}
	extra["has_to_stay"] = staying
	if view.Words != "" {
		extra["what_the_person_said"] = view.Words
	}
	parsed, err := s.askAboutRules(ctx, d, providers.RoleJudge, providers.PurposeReviewRule, extra, active)
	if err != nil {
		return model.RuleReview{}, nil, err
	}
	approve, decided := parsed["approve"].(bool)
	reason, _ := parsed["reason"].(string)
	reason = strings.TrimSpace(reason)
	if !decided || reason == "" {
		return model.RuleReview{}, nil, errors.New("the review has no decision with a reason")
	}
	return model.RuleReview{Approved: approve, Reason: reason, By: ruleReviewer, At: s.clock().NowISO()}, stringSlice(parsed["replaces"]), nil
}

// personHolds says whether agents have to leave a rule on for the sake of a new
// one: a person confirmed it, or supplied it and the factory wrote the new one.
func personHolds(other, rule model.Lesson) bool {
	return other.PolicyConfirmedBy != "" || other.Source == model.RuleSupplied && rule.Source == model.RuleDiscovered
}

// sameRule says whether two readings of a rule say the same about the same cases.
// A test or a review of one counts for the other only then.
func sameRule(a, b model.Lesson) bool {
	return a.Statement == b.Statement && (len(a.Scope) == 0 && len(b.Scope) == 0 || reflect.DeepEqual(a.Scope, b.Scope))
}

// testsDecide says whether test results already keep a rule off. No reviewer can
// overrule them. Such a rule may have waited since a person decided here.
func testsDecide(rule model.Lesson, d model.Domain) bool {
	return rule.Impact != nil && testsAgainst(rule, d, *rule.Impact) != ""
}

func (s *Service) reviewFailed(rule model.Lesson) error {
	s.Host.RuleMu().Lock()
	defer s.Host.RuleMu().Unlock()
	now, err := s.getLesson(rule.ID)
	if err != nil || ruleState(now) != model.RuleWaiting {
		return err
	}
	if now.Review == nil {
		now.Review = &model.RuleReview{}
	}
	if now.Review.Failed++; now.Review.Failed == maxFailedReviews {
		s.tellOwner(now, "A rule waits for your approval", now.WaitReason+", and no agent could review it")
	}
	return s.save("lesson", now.ID, now)
}

// applyReview acts on a decision, unless a person, a new setting or a change in
// the rules that are on came first. The rule then waits for the next review.
func (s *Service) applyReview(rule model.Lesson, reviewed model.Domain, review model.RuleReview, replaces []string, report *model.RuleReport) error {
	s.Host.RuleMu().Lock()
	defer s.Host.RuleMu().Unlock()
	d, err := s.getDomain(rule.DomainID)
	if err != nil {
		return err
	}
	seen := rule
	if rule, err = s.getLesson(rule.ID); err != nil || ruleState(rule) != model.RuleWaiting || rule.WaitReason != seen.WaitReason || !sameRule(rule, seen) || !agentsDecide(d) || d.CurrentConfigurationID != reviewed.CurrentConfigurationID {
		return err
	}
	if testsDecide(rule, d) {
		// It stays in testing until there are more cases.
		rule.WaitReason = ""
		return s.save("lesson", rule.ID, rule)
	}
	var leaving []string
	needsTest := rule.Impact == nil && rule.Source != model.RuleSupplied && rule.About != model.RuleAboutTeam
	if review.Approved {
		if _, err := s.asActive(rule); err != nil {
			review.Approved, review.Reason = false, err.Error()
		}
	}
	for _, other := range s.ActiveRules(d) {
		// The reviewer may see a contradiction that nobody saw before.
		if review.Approved && other.ID != rule.ID && contains(replaces, other.ID) {
			rule.ConflictsWith = appendUnique(rule.ConflictsWith, other.ID)
		}
	}
	for review.Approved && !needsTest {
		other, clash := s.RuleConflict(rule, leaving...)
		if !clash {
			break
		}
		if !contains(replaces, other.ID) || personHolds(other, rule) {
			review.Approved, review.Reason = false, "it contradicts a rule that stays on: "+other.Statement
		}
		leaving = append(leaving, other.ID)
	}
	if rule.Review = &review; review.Approved && needsTest {
		// This only lets the test start. A rule that needs approval after it is
		// reviewed again, with the results.
		rule.Review = nil
	}
	switch {
	case !review.Approved:
		rule.State, rule.WaitReason = model.LessonPaused, ""
		markPaused(&rule, ruleReviewer, "the reviewing agent refused it: "+review.Reason)
		if err := s.save("lesson", rule.ID, rule); err != nil {
			return err
		}
		if err := s.CloseConflict(rule, false, ruleReviewer, review.Reason); err != nil {
			return err
		}
		report.Paused = append(report.Paused, s.RuleView(rule))
	case needsTest:
		rule.WaitReason = ""
		if err := s.save("lesson", rule.ID, rule); err != nil {
			return err
		}
	default:
		why := "the reviewing agent chose another rule over it: " + rule.Statement + " (" + review.Reason + ")"
		if rule, err = s.replaceRules(rule, ruleReviewer, leaving, why); err != nil {
			return err
		}
		if err := s.CloseConflict(rule, true, ruleReviewer, review.Reason); err != nil {
			return err
		}
		for _, id := range leaving {
			if other, err := s.getLesson(id); err == nil {
				report.Paused = append(report.Paused, s.RuleView(other))
			}
		}
		report.SwitchedOn = append(report.SwitchedOn, s.RuleView(rule))
	}
	s.event("rule_review", map[string]any{"lesson_id": rule.ID, "domain_id": rule.DomainID, "approved": review.Approved, "reason": review.Reason, "actor_id": ruleReviewer})
	return nil
}
