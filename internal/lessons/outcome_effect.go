package lessons

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	methodCounterfactual = "counterfactual"
	methodControl        = "difference_in_differences"
	methodBeforeAfter    = "before_after"
)

// expectedWithout is what the metric would have been without the action. A given
// counterfactual wins. With a control group it is the earlier value moved the way
// the control moved: by the same share when all values are positive, so groups of
// different size compare, and by the same amount otherwise. With neither, it is
// the earlier value, which cannot tell an effect from a season.
func expectedWithout(pre float64, controlPre, controlPost, counterfactual *float64) (float64, string) {
	switch {
	case counterfactual != nil:
		return *counterfactual, methodCounterfactual
	case controlPre != nil && controlPost != nil:
		if pre > 0 && *controlPre > 0 && *controlPost > 0 {
			return pre * *controlPost / *controlPre, methodControl
		}
		return pre + *controlPost - *controlPre, methodControl
	default:
		return pre, methodBeforeAfter
	}
}

// measureAction scores an action against what would have happened without it. A
// guardrail that got worse than allowed makes the action a degraded one, however
// well the main metric did.
func measureAction(score *model.OutcomeScore, in OutcomeInput, cfg model.OutcomeAutonomyConfig, higherIsBetter bool) {
	pre, post := *score.PreMetric, *score.PostMetric
	expected, method := expectedWithout(pre, in.ControlPre, in.ControlPost, in.Counterfactual)
	lift := post - expected
	if !higherIsBetter {
		lift = -lift
	}
	rel := lift / max(absFloat(expected), 1)
	score.Method, score.Expected = method, &expected
	switch {
	case rel >= cfg.RollbackDegrade:
		score.ActionResult, score.Held, score.Score = model.ActionImproved, true, 1
	case rel <= -cfg.RollbackDegrade:
		score.ActionResult, score.Held, score.Score = model.ActionDegraded, false, 0
	default:
		score.ActionResult, score.Held, score.Score = model.ActionUnchanged, true, 0.6
	}
	score.GuardrailsBreached, score.GuardrailsUnknown = judgeGuardrails(in.Guardrails, cfg)
	if cfg.ControlField != "" && method == methodBeforeAfter {
		score.GuardrailsUnknown = append(score.GuardrailsUnknown, "control group "+cfg.ControlField)
	}
	if len(score.GuardrailsBreached) > 0 {
		score.ActionResult, score.Held, score.Score = model.ActionDegraded, false, 0
	}
}

// judgeGuardrails names the guardrails that got too much worse, and those that
// nobody can judge because a value or the direction is missing.
func judgeGuardrails(readings []model.GuardrailReading, cfg model.OutcomeAutonomyConfig) (breached, unknown []string) {
	configured := map[string]model.GuardrailConfig{}
	for _, rail := range cfg.Guardrails {
		configured[rail.Field] = rail
	}
	read := map[string]bool{}
	for _, item := range readings {
		read[item.Name] = true
		rail := configured[item.Name]
		// The domain's own limit decides, so a report cannot loosen it.
		direction, allowed := rail.HigherIsBetter, rail.MaxDegrade
		if direction == nil {
			direction = item.HigherIsBetter
			allowed = item.MaxDegrade
		}
		if allowed <= 0 {
			allowed = cfg.RollbackDegrade
		}
		if item.Pre == nil || item.Post == nil || direction == nil {
			unknown = append(unknown, item.Name)
			continue
		}
		expected, _ := expectedWithout(*item.Pre, item.ControlPre, item.ControlPost, nil)
		worse := expected - *item.Post
		if !*direction {
			worse = -worse
		}
		// Shares such as a margin are far below one, so the scale is the value itself.
		scale := absFloat(expected)
		if scale == 0 {
			scale = 1
		}
		if worse/scale >= allowed {
			breached = append(breached, item.Name)
		}
	}
	for _, rail := range cfg.Guardrails {
		if !read[rail.Field] {
			unknown = append(unknown, rail.Field)
		}
	}
	return breached, unknown
}

// guardrailsAgainst says why recent actions keep a finding type from growing.
func guardrailsAgainst(recent []model.OutcomeScore) string {
	for _, item := range recent {
		if len(item.GuardrailsBreached) > 0 {
			return "a recent action made a guardrail metric worse: " + strings.Join(item.GuardrailsBreached, ", ")
		}
		if len(item.GuardrailsUnknown) > 0 {
			return "a recent action has no reading for " + strings.Join(item.GuardrailsUnknown, ", ")
		}
	}
	return ""
}

func badComparison(in OutcomeInput) string {
	if (in.ControlPre == nil) != (in.ControlPost == nil) {
		return "a control group needs both control_pre and control_post"
	}
	seen := map[string]bool{}
	for _, item := range in.Guardrails {
		if strings.TrimSpace(item.Name) == "" {
			return "each guardrail needs a name"
		}
		if seen[item.Name] {
			return fmt.Sprintf("guardrail %s is given twice", item.Name)
		}
		seen[item.Name] = true
		if (item.ControlPre == nil) != (item.ControlPost == nil) {
			return "guardrail " + item.Name + " needs both control_pre and control_post"
		}
	}
	return ""
}

// readComparisons reads the control group and the guardrails after an action. It
// reports false when one that was read before the action cannot be read now.
func readComparisons(cfg model.OutcomeAutonomyConfig, action model.Action, state map[string]any) (*float64, []model.GuardrailReading, bool) {
	var control *float64
	if action.PreControl != nil {
		n, ok := learning.ParseScoreNumber(state[cfg.ControlField])
		if !ok {
			return nil, nil, false
		}
		control = &n
	}
	var rails []model.GuardrailReading
	for _, rail := range cfg.Guardrails {
		pre, had := action.PreGuardrails[rail.Field]
		if !had {
			continue
		}
		post, ok := learning.ParseScoreNumber(state[rail.Field])
		if !ok {
			return nil, nil, false
		}
		rails = append(rails, model.GuardrailReading{Name: rail.Field, Pre: &pre, Post: &post, HigherIsBetter: rail.HigherIsBetter, MaxDegrade: rail.MaxDegrade})
	}
	return control, rails, true
}
