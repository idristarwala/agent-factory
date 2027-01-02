package engine

import (
	"fmt"
	"math"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// liveStats is how a confirmed pattern did on cases that arrived after it was
// confirmed. effect is on the scale of the baseline, so 1 means as confirmed
// and a negative value means the opposite happened.
type liveStats struct {
	support   int
	effect    float64
	direction string
	p         float64
	// tooFewToTell means even a pattern that still holds could not be
	// significant on this many cases.
	tooFewToTell bool
}

// livePatternStats compares new outcomes in the pattern's slice with what the
// pattern says. Only settled answers and measured values count: a case without
// an outcome says nothing, and the factory's own proposal is not evidence.
func (f *Factory) livePatternStats(d model.Domain, rec model.PatternMonitorRecord) liveStats {
	unknown := liveStats{direction: "unknown", p: 1}
	slice, validated := f.monitoredPattern(rec)
	rows, err := f.findDomain("case", rec.DomainID)
	if err != nil {
		return unknown
	}
	policy := f.discoveryPolicy(d)
	scope := patternApprovalScope(d, slice)
	expected, hasAnswer := f.patternAnswer(rec)
	opts := AssessOptions{HeldOut: true}
	better, worse := 0, 0
	var exposed, pool []learning.MatchRecord
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		where := scopeLookup{CaseID: c.ID, Input: c.Input, Metadata: c.Metadata}
		verdict := scopeAppliesLookup(scope, where)
		if verdict == "cannot_tell" && c.SnapshotID != "" {
			where.Facts, _ = f.SnapshotFacts(c.SnapshotID)
			verdict = scopeAppliesLookup(scope, where)
		}
		inSlice := verdict == "applies"
		if inSlice {
			switch fmt.Sprint(c.Metadata["pattern_support"]) {
			case "better":
				better++
				continue
			case "worse":
				worse++
				continue
			}
		}
		if rec.StartedAt != "" && stampAfter(rec.StartedAt, c.CreatedAt) {
			continue
		}
		if inSlice && hasAnswer {
			if truth, ok := f.groundTruth(c, opts); ok {
				if learning.AnswersEqual(truth, expected) {
					better++
				} else {
					worse++
				}
			}
			continue
		}
		item, ok := f.matchRecord(c, policy, opts)
		if !ok {
			continue
		}
		item.Slice = ""
		if inSlice {
			item.Slice = slice
			exposed = append(exposed, item)
		}
		pool = append(pool, item)
	}
	if n := better + worse; n > 0 {
		return agreementStats(better, n, rec.BaselineEffect, f.monitorPolicy(d).Alpha)
	}
	if slice == "" || validated == 0 {
		return unknown
	}
	return comparedStats(learning.MatchControls(slice, "", exposed, pool, policy.MatchDimensions, policy.MinControls, nil), validated, rec.BaselineEffect)
}

// agreementStats is for a pattern that names the answer.
func agreementStats(better, n int, baseline, alpha float64) liveStats {
	out := liveStats{
		support: n, effect: float64(better) / float64(n), direction: "holds",
		p: learning.BinomialTail(better, n), tooFewToTell: learning.BinomialTail(n, n) > alpha,
	}
	if baseline > 0 && out.effect+0.15 < baseline {
		out.direction = "weakened"
	}
	if 2*better < n {
		out.direction = "reversed"
	}
	return out
}

// comparedStats is for a pattern that says the slice differs from the rest. It
// repeats the matched comparison that confirmed the pattern.
func comparedStats(match learning.MatchResult, validated, baseline float64) liveStats {
	if match.ExposedN == 0 || match.ControlN == 0 || !match.Balanced || match.Limitation == "missing or poorly matched controls" {
		return liveStats{direction: "unknown", p: 1}
	}
	ratio := math.Max(-1, math.Min(1, match.Effect/validated))
	out := liveStats{support: match.ExposedN, effect: ratio * baseline, direction: "holds"}
	if se := (match.EffectHigh - match.Effect) / 1.96; se > 0 {
		out.p = learning.ClampPValue(math.Erfc(math.Abs(match.Effect) / se / math.Sqrt2))
		out.tooFewToTell = math.Abs(validated) < 1.96*se
	} else if match.Effect == 0 {
		out.p = 1
	}
	switch {
	case ratio < 0:
		out.direction = "reversed"
	case ratio < 0.85:
		out.direction = "weakened"
	}
	return out
}

// monitoredPattern returns the slice and the confirmed difference between the
// slice and its controls, which is 0 when none was measured.
func (f *Factory) monitoredPattern(rec model.PatternMonitorRecord) (string, float64) {
	slice, patternID := "", rec.PatternID
	if finding, err := f.GetFinding(first(rec.FindingID, rec.PatternID)); err == nil && finding.ID != "" {
		slice, patternID = finding.Slice, finding.PatternID
	}
	pattern, err := f.GetPattern(patternID)
	if err != nil {
		return slice, 0
	}
	return first(slice, pattern.Slice), pattern.Match.Effect
}

// patternAnswer is the answer the pattern's lesson gives in its slice.
func (f *Factory) patternAnswer(rec model.PatternMonitorRecord) (any, bool) {
	if rec.LessonID == "" {
		return nil, false
	}
	lesson, err := f.getLesson(rec.LessonID)
	if err != nil || learning.HasNumericAdjustment(lesson.Effect) {
		return nil, false
	}
	answer, ok := lesson.Effect["answer"]
	return answer, ok && answer != nil
}
