package discovery

import (
	"github.com/idristarwala/agent-factory/internal/learning"
)

// MeanDifferenceEffect is the discovery slice-versus-rest mean gap. Holdout
// direction uses this rather than a detector count.
func MeanDifferenceEffect(cand Pattern, records []map[string]any) float64 {
	in, rest := splitMeasure(cand, cand.over(records), cand.Measure)
	if len(in) >= 2 && len(rest) >= 2 {
		return meanOf(in) - meanOf(rest)
	}
	return cand.Effect
}

// holdoutFindingConfirms re-tests a finding on the holdout rows. Support alone
// never confirms. A lasting slice needs significance, effect size, and the same
// direction. A level shift needs a change-point or a settled post-shift level.
// A past event needs a post-shift check that the slice returned to the rest.
func holdoutFindingConfirms(cand Pattern, holdout []map[string]any) bool {
	if len(holdout) == 0 {
		return false
	}
	if cand.EventOver {
		return eventOverHoldoutConfirms(cand, holdout)
	}
	if cand.LevelShift && cand.readings == nil && changeKind(cand.Mechanism) == "swing" {
		return swingAgrees(cand, holdout)
	}
	if cand.LevelShift {
		return levelShiftHoldoutConfirms(cand, holdout)
	}
	return lastingSliceHoldoutConfirms(cand, holdout)
}

func lastingSliceHoldoutConfirms(cand Pattern, holdout []map[string]any) bool {
	measure := cand.Measure
	in, rest := splitMeasure(cand, holdout, measure)
	if len(in) < 2 {
		return false
	}
	if len(rest) < 2 {
		shift := cand
		shift.LevelShift = true
		return levelShiftHoldoutConfirms(shift, holdout)
	}
	p := discoverySlicePValue(cand, holdout, measure)
	if cand.QueryKind == discoveryKindClaim && p > learning.DefaultAlpha {
		p = 2 * outsidePeers(cand, holdout, measure)
	}
	if p > learning.DefaultAlpha {
		return false
	}
	if !learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) {
		return false
	}
	effect := meanOf(in) - meanOf(rest)
	if effect == 0 {
		return false
	}
	if cand.Effect == 0 || (effect > 0) != (cand.Effect > 0) {
		return false
	}
	return true
}

func levelShiftHoldoutConfirms(cand Pattern, holdout []map[string]any) bool {
	measure := cand.Measure
	_, rest := splitMeasure(cand, holdout, measure)
	if len(rest) >= 2 {
		return lastingSliceHoldoutConfirms(cand, holdout)
	}
	values := sliceSeriesValues(cand, holdout, measure)
	if len(values) < 8 {
		return cand.readings != nil && settledSeriesHoldout(cand, holdout)
	}
	spread := seriesSpread(values)
	claimed := abs(cand.Effect)
	if claimed == 0 {
		return false
	}
	if spread < 1e-9 {
		if claimed < 0.1*maxFloat(abs(meanOf(values)), 1) {
			return false
		}
	} else if claimed+1e-12 < learning.DefaultEffectD*spread {
		return false
	}
	if levelShiftEffectPasses(cand, holdout, measure) {
		idx := levelShiftIndex(cand, holdout, measure, values)
		if idx >= 2 && idx <= len(values)-2 {
			effect := meanOf(values[idx:]) - meanOf(values[:idx])
			if effect != 0 && (cand.Effect == 0 || (effect > 0) == (cand.Effect > 0)) &&
				(spread < 1e-9 || abs(effect)+1e-12 >= learning.DefaultEffectD*spread) &&
				abs(effect)+1e-12 >= 0.5*claimed {
				return true
			}
		}
	}
	return settledSeriesHoldout(cand, holdout)
}

func settledSeriesHoldout(cand Pattern, holdout []map[string]any) bool {
	values := sliceSeriesValues(cand, holdout, cand.Measure)
	// A finding measured by period has one reading for many rows.
	if len(values) < 8 && (cand.readings == nil || len(values) < holdoutMinReadings) {
		return false
	}
	if cand.BeforeLevel == 0 && cand.AfterLevel == 0 {
		return false
	}
	mean := meanOf(values)
	shift := abs(cand.AfterLevel - cand.BeforeLevel)
	if shift == 0 {
		shift = abs(cand.Effect)
	}
	if shift == 0 {
		return false
	}
	// The holdout must stay at the new level, or go on in the same direction as a slow
	// change does, and stay away from the old level.
	further := cand.AfterLevel != cand.BeforeLevel && (mean > cand.AfterLevel) == (cand.AfterLevel > cand.BeforeLevel)
	if abs(mean-cand.AfterLevel) > 0.5*shift && !further {
		return false
	}
	if abs(mean-cand.BeforeLevel) <= 0.5*shift {
		return false
	}
	return true
}

// FillShiftLevels stores the series means before and after the change point.
func FillShiftLevels(hit *Pattern, records []map[string]any, measure string) {
	if hit != nil {
		fillShiftLevels(hit, hit.over(records), measure)
	}
}

func fillShiftLevels(hit *Pattern, records []map[string]any, measure string) {
	if hit == nil {
		return
	}
	values := sliceSeriesValues(*hit, records, measure)
	if len(values) < 4 {
		return
	}
	idx := levelShiftIndex(*hit, records, measure, values)
	if idx < 2 || idx > len(values)-2 {
		return
	}
	hit.BeforeLevel = meanOf(values[:idx])
	hit.AfterLevel = meanOf(values[idx:])
}

func eventOverHoldoutConfirms(cand Pattern, holdout []map[string]any) bool {
	in, rest := splitMeasure(cand, holdout, cand.Measure)
	if len(in) < 2 || len(rest) < 2 {
		return false
	}
	// The event is over, so the later gap must be much smaller than the discovery shift.
	effect := meanOf(in) - meanOf(rest)
	if cand.Effect != 0 && abs(effect) >= 0.5*abs(cand.Effect) && (effect > 0) == (cand.Effect > 0) {
		return false
	}
	if cand.Effect == 0 && discoverySlicePValue(cand, holdout, cand.Measure) <= learning.DefaultAlpha &&
		learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) {
		return false
	}
	return true
}

func queryHitSignificant(hit Pattern) bool {
	return hit.PValue <= learning.DefaultAlpha
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
