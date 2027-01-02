package causal

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/idristarwala/agent-factory/internal/regress"
)

// hiddenBias follows Cinelli and Hazlett (2020), "Making sense of sensitivity".
func hiddenBias(ctx context.Context, d treatmentData, folds []int, ry, rt []float64, effect regress.Coef, levels int) (HiddenBias, error) {
	df := float64(len(ry) - levels - 1)
	if effect.SE <= 0 {
		return HiddenBias{}, nil
	}
	robust := func(f float64) float64 {
		if f <= 0 {
			return 0
		}
		return round6(0.5 * (math.Sqrt(f*f*f*f+4*f*f) - f*f))
	}
	// The strength to remove depends on how much of the outcome the treatment
	// explains. The strength to doubt uses the robust interval as well.
	left := make([]float64, len(ry))
	for i := range ry {
		left[i] = ry[i] - effect.Estimate*rt[i]
	}
	unexplained := sumSquares(left)
	plainSE := math.Sqrt(unexplained / df / sumSquares(rt))
	if plainSE == 0 {
		return HiddenBias{ToRemove: 1, ToDoubt: 1}, nil
	}
	f := math.Abs(effect.Estimate) / plainSE / math.Sqrt(df)
	margin := (effect.High - effect.Low) / 2
	out := HiddenBias{ToRemove: robust(f), ToDoubt: robust(f * (1 - margin/math.Max(math.Abs(effect.Estimate), 1e-300)))}
	worst := -1.0
	for _, name := range confoundersOf(d.features) {
		y0, t0, err := residuals(ctx, d, folds, name)
		if err != nil {
			return out, err
		}
		slope := slopeOf(t0, y0)
		without := 0.0
		for i := range y0 {
			without += (y0[i] - slope*t0[i]) * (y0[i] - slope*t0[i])
		}
		strengthT := clip(1-sumSquares(rt)/sumSquares(t0), 0, 0.999)
		strengthY := clip(1-unexplained/without, 0, 0.999)
		shared := clip(strengthT*strengthT/((1-strengthT)*(1-strengthT)), 0, 0.999)
		onT := clip(strengthT/(1-strengthT), 0, 0.999)
		onY := clip(math.Pow((1+math.Sqrt(shared))/math.Sqrt(1-shared), 2)*strengthY/(1-strengthY), 0, 1)
		bias := plainSE * math.Sqrt(df) * math.Sqrt(onY*onT/(1-onT))
		if bias > worst {
			worst = bias
			kept := math.Copysign(math.Max(0, math.Abs(effect.Estimate)-bias), effect.Estimate)
			out.Strongest, out.WithAnother = name, &kept
		}
	}
	out.Fragile = out.ToDoubt < 0.05
	return out, nil
}

func confoundersOf(features []feature) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range features {
		if !seen[f.from] && !containsNul(f.from) {
			seen[f.from] = true
			out = append(out, f.from)
		}
	}
	return out
}

func containsNul(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return true
		}
	}
	return false
}

// refute runs the checks. It reports whether the check on the order of events ran,
// because only that one can show that something else moved first.
func refute(ctx context.Context, d treatmentData, s stage, rt []float64, segments []string, out *TreatmentEffect) (bool, error) {
	out.Checks = append(out.Checks, shuffled(s, rt))
	next, rows := following(d, rt)
	timed := len(rows) >= minTreatRows && sumSquares(next) > 0
	if timed {
		part := stage{lost: s.lost}
		now, later := make([]float64, len(rows)), make([]float64, len(rows))
		for k, i := range rows {
			part.y, part.clusters = append(part.y, s.y[i]), append(part.clusters, s.clusters[i])
			now[k], later[k] = rt[i], next[i]
		}
		fit, err := part.slopes(ctx, []string{"now", "later"}, [][]float64{now, later})
		switch {
		case ctx.Err() != nil:
			return false, ctx.Err()
		case err != nil:
			timed = false
		default:
			passed := fit[1].PValue > DefaultAlpha
			detail := "the treatment of the next period does not predict the outcome of this one"
			if !passed {
				detail = "the treatment of the next period already predicts the outcome of this one, so something else moves both, or people act ahead of it"
			}
			out.Checks = append(out.Checks, Refutation{Kind: "placebo_treatment", Estimate: fit[1].Estimate, Passed: passed, Detail: detail})
		}
	}
	if !timed {
		out.Notes = append(out.Notes, "without a unit and a time column with several periods, nothing shows whether the outcome moved before the treatment")
	}
	stable, ran, err := stability(ctx, d, s.withoutSegments(ctx, d, rt, segments), rt, out.Effect.Estimate)
	if err != nil {
		return false, err
	}
	if ran {
		out.Checks = append(out.Checks, stable)
	} else {
		timed = false
		out.Notes = append(out.Notes, "no pair of subsets has enough data to compare the effect")
	}
	return timed, nil
}

// shuffled flips the sign of whole clusters at random, which breaks the link with
// the treatment and keeps everything else.
func shuffled(s stage, rt []float64) Refutation {
	score := map[int]float64{}
	for i, v := range rt {
		score[s.clusters[i]] += v * s.y[i]
	}
	keys := make([]int, 0, len(score))
	for k := range score {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	real := 0.0
	for _, k := range keys {
		real += score[k]
	}
	const draws = 999
	rng, atLeast, largest := rand.New(rand.NewSource(1)), 1, 0.0
	for i := 0; i < draws; i++ {
		fake := 0.0
		for _, k := range keys {
			if rng.Intn(2) == 0 {
				fake += score[k]
			} else {
				fake -= score[k]
			}
		}
		if math.Abs(fake) >= math.Abs(real)*(1-1e-12) {
			atLeast++
		}
		largest = math.Max(largest, math.Abs(fake))
	}
	p := float64(atLeast) / (draws + 1)
	return Refutation{Kind: "shuffled_placebo", Estimate: largest / sumSquares(rt), Passed: p <= DefaultAlpha,
		Detail: fmt.Sprintf("%.1f%% of random treatments look as strong as the real one", 100*p)}
}

// following is the treatment of the next row of the same unit, and the rows that
// have one.
func following(d treatmentData, rt []float64) ([]float64, []int) {
	next := make([]float64, len(rt))
	if d.unit == nil || d.when == nil {
		return next, nil
	}
	by := map[string][]int{}
	for i, u := range d.unit {
		by[u] = append(by[u], i)
	}
	var rows []int
	for _, at := range by {
		sort.SliceStable(at, func(a, b int) bool { return Earlier(d.when[at[a]], d.when[at[b]]) })
		for start := 0; start < len(at); {
			end := start
			for end < len(at) && d.when[at[end]] == d.when[at[start]] {
				end++
			}
			if end == len(at) {
				break
			}
			sum, n := 0.0, 0
			for k := end; k < len(at) && d.when[at[k]] == d.when[at[end]]; k++ {
				sum, n = sum+rt[at[k]], n+1
			}
			for k := start; k < end; k++ {
				next[at[k]] = sum / float64(n)
				rows = append(rows, at[k])
			}
			start = end
		}
	}
	sort.Ints(rows)
	return next, rows
}

// withoutSegments takes the differences between segments out of the outcome, so
// that an effect which truly depends on them does not look unstable.
func (s stage) withoutSegments(ctx context.Context, d treatmentData, rt []float64, segments []string) stage {
	out := s
	for _, name := range segments {
		labels := segmentLabels(d.kept, name)
		whole, part := map[string][2]float64{}, 0.0
		for i, v := range rt {
			w := whole[labels[i]]
			whole[labels[i]] = [2]float64{w[0] + v*out.y[i], w[1] + v*v}
		}
		overall := slopeOf(rt, out.y)
		y := append([]float64{}, out.y...)
		for i, v := range rt {
			if w := whole[labels[i]]; w[1] > 0 {
				part = w[0]/w[1] - overall
				y[i] -= part * v
			}
		}
		out.y = y
	}
	return out
}

// stability compares the effect in parts of the data that should agree: the
// earlier and later half, two random sets of units, and high and low values of each
// confounder's own prediction of the treatment.
func stability(ctx context.Context, d treatmentData, s stage, rt []float64, effect float64) (Refutation, bool, error) {
	type split struct {
		name string
		in   []bool
	}
	var splits []split
	n := len(rt)
	if seen := codes(d.when); seen != nil && distinct(seen) >= 4 {
		order := append([]string{}, d.when...)
		sort.SliceStable(order, func(a, b int) bool { return Earlier(order[a], order[b]) })
		half, in := order[n/2], make([]bool, n)
		for i, w := range d.when {
			in[i] = Earlier(w, half)
		}
		splits = append(splits, split{"the earlier and the later half", in})
	}
	group := codes(d.unit)
	if group == nil {
		group = s.clusters
	}
	coin, rng, in := map[int]bool{}, rand.New(rand.NewSource(1)), make([]bool, n)
	for i := range in {
		if _, ok := coin[group[i]]; !ok {
			coin[group[i]] = rng.Intn(2) == 0
		}
		in[i] = coin[group[i]]
	}
	splits = append(splits, split{"two random sets of units", in})
	predicted := make([]float64, n)
	for i := range predicted {
		predicted[i] = d.t[i] - rt[i]
	}
	if sumSquares(centered(predicted)) > 1e-9*sumSquares(d.t) {
		order := append([]float64{}, predicted...)
		sort.Float64s(order)
		in := make([]bool, n)
		for i, v := range predicted {
			in[i] = v < order[n/2]
		}
		splits = append(splits, split{"rows that were likely and unlikely to be treated", in})
	}
	var raw, gaps []float64
	var names []string
	for _, sp := range splits {
		part, inside := make([]float64, n), 0.0
		for i, v := range rt {
			if sp.in[i] {
				part[i] = v
				inside += v * v
			}
		}
		if total := sumSquares(rt); inside < 0.02*total || inside > 0.98*total {
			continue
		}
		fit, err := s.slopes(ctx, []string{"all", "difference"}, [][]float64{rt, part})
		if err != nil {
			if ctx.Err() != nil {
				return Refutation{}, false, ctx.Err()
			}
			continue
		}
		raw, gaps, names = append(raw, fit[1].PValue), append(gaps, fit[1].Estimate), append(names, sp.name)
	}
	out := Refutation{Kind: "subset_stability", Passed: true, Detail: fmt.Sprintf("the effect agrees between %d pairs of subsets", len(raw))}
	if len(raw) == 0 {
		return Refutation{}, false, nil
	}
	for i, p := range holm(raw) {
		if math.Abs(gaps[i]) > math.Abs(out.Estimate) {
			out.Estimate = gaps[i]
		}
		if p <= DefaultAlpha && math.Abs(gaps[i]) > 0.5*math.Abs(effect) && out.Passed {
			out.Passed, out.Detail = false, fmt.Sprintf("the effect differs by %.3g between %s, so another cause is at work or the effect depends on something that is not among the segments", gaps[i], names[i])
		}
	}
	return out, true, nil
}
