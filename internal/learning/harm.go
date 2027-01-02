package learning

import (
	"math"
	"strings"
)

// Verdicts that count as a passed assessment.
const (
	VerdictNoRegressions = "passed_no_regressions"
	// VerdictBoundedHarm means some held-out cases got worse, within the
	// tolerance declared before the assessment.
	VerdictBoundedHarm = "passed_bounded_harm"
)

// PassingAssessment reports whether a stored assessment verdict is a pass.
func PassingAssessment(verdict string) bool {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "supports", "passed", VerdictNoRegressions, VerdictBoundedHarm:
		return true
	}
	return false
}

// HarmUpperBound is the 95% Wilson upper limit for the share of cases that get
// worse, given broken of evaluated.
func HarmUpperBound(broken, evaluated int) float64 {
	if evaluated < 1 {
		return 1
	}
	const z = 1.96
	n := float64(evaluated)
	rate := math.Min(1, math.Max(0, float64(broken)/n))
	mid := rate + z*z/(2*n)
	spread := z * math.Sqrt(rate*(1-rate)/n+z*z/(4*n*n))
	return math.Min(1, (mid+spread)/(1+z*z/n))
}

// HarmPolicy is the predeclared non-inferiority rule for lesson assessment.
type HarmPolicy struct {
	Strict      bool    `json:"strict"`
	MaxHarmRate float64 `json:"max_harm_rate"`
	MaxCaseHarm float64 `json:"max_case_harm"`
	Alpha       float64 `json:"alpha"`
	MinChanged  int     `json:"min_changed"`
	LessonKind  string  `json:"lesson_kind,omitempty"`
	DomainRisk  string  `json:"domain_risk,omitempty"`
}

// HarmCase is one degraded held-out case recorded for review.
type HarmCase struct {
	CaseID    string  `json:"case_id"`
	Magnitude float64 `json:"magnitude"`
	Critical  bool    `json:"critical"`
}

// HarmDecision is the bounded-harm verdict for one assessment.
type HarmDecision struct {
	Pass          bool       `json:"pass"`
	Verdict       string     `json:"verdict"`
	Reason        string     `json:"reason"`
	Policy        HarmPolicy `json:"policy"`
	HarmRate      float64    `json:"harm_rate"`
	HarmUpper     float64    `json:"harm_upper"`
	MaxObserved   float64    `json:"max_observed_harm"`
	NetPValue     float64    `json:"net_p_value"`
	DegradedCases []HarmCase `json:"degraded_cases"`
	CriticalCount int        `json:"critical_count"`
}

// DefaultHarmPolicy returns the documented default for a lesson kind.
// Judgment lessons use bounded tolerance. Policy lessons and high-risk domains
// keep the strict zero-regression rule unless a domain opts out.
func DefaultHarmPolicy(kind, risk string, hMax float64, strictOverride *bool) HarmPolicy {
	if hMax <= 0 {
		hMax = 0.05
	}
	policy := HarmPolicy{
		MaxHarmRate: hMax, MaxCaseHarm: 1, Alpha: DefaultAlpha, MinChanged: 1,
		LessonKind: kind, DomainRisk: risk,
	}
	strict := strings.EqualFold(kind, "policy") || strings.EqualFold(risk, "high") || strings.EqualFold(risk, "critical")
	if strictOverride != nil {
		strict = *strictOverride
	}
	policy.Strict = strict
	return policy
}

// EvaluateHarm applies the strict or bounded harm rule. Every degraded case is
// retained in the decision even when the lesson is allowed to proceed.
func EvaluateHarm(fixed, broken, evaluated int, pValue, harm, noiseHarm float64, cases []HarmCase, policy HarmPolicy) HarmDecision {
	if policy.Alpha <= 0 {
		policy.Alpha = DefaultAlpha
	}
	if policy.MaxCaseHarm <= 0 {
		policy.MaxCaseHarm = 1
	}
	if policy.MaxHarmRate <= 0 {
		policy.MaxHarmRate = 0.05
	}
	if evaluated < 1 {
		evaluated = fixed + broken
	}
	rate := 0.0
	if evaluated > 0 {
		rate = float64(broken) / float64(evaluated)
	}
	maxObs := 0.0
	critical := 0
	for _, item := range cases {
		if item.Magnitude > maxObs {
			maxObs = item.Magnitude
		}
		if item.Critical {
			critical++
		}
	}
	upper := HarmUpperBound(broken, evaluated)
	decision := HarmDecision{
		Policy: policy, HarmRate: rate, HarmUpper: upper, MaxObserved: maxObs,
		NetPValue: pValue, DegradedCases: append([]HarmCase{}, cases...), CriticalCount: critical,
	}
	if !ValidPValue(pValue) {
		decision.Verdict = "failed"
		decision.Reason = "invalid p-value"
		return decision
	}
	if critical > 0 {
		decision.Verdict = "failed"
		decision.Reason = "critical safety regression"
		return decision
	}
	if maxObs > policy.MaxCaseHarm {
		decision.Verdict = "failed"
		decision.Reason = "harm magnitude exceeds the predeclared case tolerance"
		return decision
	}
	if policy.Strict {
		if broken > 0 {
			decision.Verdict = "failed"
			decision.Reason = "held-out regressions"
			return decision
		}
		decision.Pass = true
		decision.Verdict = VerdictNoRegressions
		decision.Reason = "strict zero-regression policy"
		return decision
	}
	// With no broken case there is no harm to bound, only a small sample, which
	// the minimum number of held-out cases already covers.
	if broken > 0 && upper > policy.MaxHarmRate {
		decision.Verdict = "failed"
		decision.Reason = "harm frequency could exceed the predeclared tolerance (95% upper bound)"
		return decision
	}
	if harm > math.Max(policy.MaxHarmRate, noiseHarm) && broken > 0 && harm > noiseHarm {
		// Mean harm above both the declared cap and the split-half noise floor.
		if harm > policy.MaxHarmRate && harm > noiseHarm+1e-12 {
			decision.Verdict = "failed"
			decision.Reason = "harm magnitude exceeds baseline noise and the declared tolerance"
			return decision
		}
	}
	if broken > 0 && fixed <= broken {
		decision.Verdict = "failed"
		decision.Reason = "net harm: degraded cases are not outnumbered by improvements"
		return decision
	}
	if broken > 0 && (pValue > policy.Alpha || fixed <= broken) {
		decision.Verdict = "inconclusive"
		decision.Reason = "net benefit is not significant at the declared alpha"
		return decision
	}
	decision.Pass = true
	if broken == 0 {
		decision.Verdict = VerdictNoRegressions
		decision.Reason = "improved_without_regressions"
		return decision
	}
	decision.Verdict = VerdictBoundedHarm
	decision.Reason = "bounded_harm_within_tolerance"
	return decision
}
