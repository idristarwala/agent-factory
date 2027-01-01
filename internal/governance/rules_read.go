package governance

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

var errRuleBudget = errors.New("the domain's spending limit stops rule learning")

// consequential is a second lock beside the model's own reading. A discovered
// rule that mentions any of these waits for a person.
var consequential = regexp.MustCompile(`(?i)\b(money|pay|pays|paid|payments?|prices?|pricing|costs?|fees?|refunds?|credits?|discounts?|budgets?|spend|spending|permissions?|access|authori[sz]\w*|approv\w*|customers?|clients?|consumers?)\b|[$€£]`)

type ruleReading struct {
	IsRule        bool
	Statement     string
	About         string
	Affects       string
	ConflictsWith []string
	FindingID     string
}

// ReadRule asks the steward to read one candidate rule.
func (s *Service) ReadRule(ctx context.Context, d model.Domain, extra map[string]any, known []model.Lesson) (statement, about, affects, findingID string, isRule bool, conflicts []string, err error) {
	got, err := s.readRule(ctx, d, extra, known)
	return got.Statement, got.About, got.Affects, got.FindingID, got.IsRule, got.ConflictsWith, err
}

func (s *Service) readRule(ctx context.Context, d model.Domain, extra map[string]any, known []model.Lesson) (ruleReading, error) {
	parsed, err := s.askForRules(ctx, d, providers.PurposeReadRule, extra, known)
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

// ParseRuleReading keeps only known values from a model reading.
func ParseRuleReading(known []model.Lesson, parsed map[string]any) (statement, about, affects, findingID string, isRule bool, conflicts []string) {
	got := parseRuleReading(known, parsed)
	return got.Statement, got.About, got.Affects, got.FindingID, got.IsRule, got.ConflictsWith
}
