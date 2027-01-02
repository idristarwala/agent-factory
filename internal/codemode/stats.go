package codemode

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"go.starlark.net/starlark"
)

const (
	DefaultAnalyticsMaxSteps = 2000000
	DefaultAnalyticsMaxRows  = 20000
	HardMaxRows              = 100000
	HardMaxSteps             = 5000000
	HardAnalyticsMaxSteps    = 20000000
)

type statsModuleValue struct {
	members starlark.StringDict
}

func statsModule(state *evalState) starlark.Value {
	return statsModuleValue{members: statsBuiltins(state)}
}

func (m statsModuleValue) String() string        { return "stats" }
func (m statsModuleValue) Type() string          { return "module" }
func (m statsModuleValue) Freeze()               { m.members.Freeze() }
func (m statsModuleValue) Truth() starlark.Bool  { return starlark.True }
func (m statsModuleValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable: stats") }
func (m statsModuleValue) Attr(name string) (starlark.Value, error) {
	if v, ok := m.members[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (m statsModuleValue) AttrNames() []string {
	names := make([]string, 0, len(m.members))
	for name := range m.members {
		names = append(names, name)
	}
	return names
}

func statsBuiltins(state *evalState) starlark.StringDict {
	return starlark.StringDict{
		"count":               starlark.NewBuiltin("count", state.statCount),
		"mean":                starlark.NewBuiltin("mean", state.statMean),
		"median":              starlark.NewBuiltin("median", state.statMedian),
		"variance":            starlark.NewBuiltin("variance", state.statVariance),
		"stdev":               starlark.NewBuiltin("stdev", state.statStdev),
		"quantile":            starlark.NewBuiltin("quantile", state.statQuantile),
		"quantiles":           starlark.NewBuiltin("quantiles", state.statQuantiles),
		"covariance":          starlark.NewBuiltin("covariance", state.statCovariance),
		"correlation":         starlark.NewBuiltin("correlation", state.statCorrelation),
		"pearson":             starlark.NewBuiltin("pearson", state.statCorrelation),
		"spearman":            starlark.NewBuiltin("spearman", state.statSpearman),
		"zscore":              starlark.NewBuiltin("zscore", state.statZScore),
		"zscores":             starlark.NewBuiltin("zscores", state.statZScores),
		"trend":               starlark.NewBuiltin("trend", state.statTrend),
		"linregress":          starlark.NewBuiltin("linregress", state.statTrend),
		"group_by":            starlark.NewBuiltin("group_by", state.statGroupBy),
		"sign_test":           starlark.NewBuiltin("sign_test", state.statSignTest),
		"binomial":            starlark.NewBuiltin("binomial", state.statBinomial),
		"welch_t":             starlark.NewBuiltin("welch_t", state.statWelchT),
		"welch":               starlark.NewBuiltin("welch", state.statWelchT),
		"fisher_exact":        starlark.NewBuiltin("fisher_exact", state.statFisherExact),
		"mann_whitney":        starlark.NewBuiltin("mann_whitney", state.statMannWhitney),
		"permutation":         starlark.NewBuiltin("permutation", state.statPermutation),
		"bh":                  starlark.NewBuiltin("bh", state.statBH),
		"benjamini_hochberg":  starlark.NewBuiltin("benjamini_hochberg", state.statBH),
		"benjamini_yekutieli": starlark.NewBuiltin("benjamini_yekutieli", state.statBY),
		"by":                  starlark.NewBuiltin("by", state.statBY),
		"cohens_d":            starlark.NewBuiltin("cohens_d", state.statCohensD),
		"cliffs_delta":        starlark.NewBuiltin("cliffs_delta", state.statCliffsDelta),
		"p_to_e":              starlark.NewBuiltin("p_to_e", state.statPToE),
		"e_bh":                starlark.NewBuiltin("e_bh", state.statEBH),
	}
}

func (s *evalState) chargeRows(n int) error {
	if n < 0 {
		n = 0
	}
	if s.maxRows > 0 && n > s.maxRows {
		return fmt.Errorf("code_mode exceeded %d row analytics cap", s.maxRows)
	}
	s.mu.Lock()
	s.stepsCharged += n
	if s.stepsCharged > s.maxChargedSteps && s.maxChargedSteps > 0 {
		s.mu.Unlock()
		return fmt.Errorf("code_mode exceeded analytics step budget")
	}
	s.mu.Unlock()
	bytes := n * rowByteCharge
	if n > 0 && bytes/rowByteCharge != n {
		bytes = int(^uint(0) >> 1)
	}
	return s.accountBytes(bytes)
}

func (s *evalState) accountBytes(n int) error {
	if n < 0 {
		n = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allocated += n
	if s.maxAlloc > 0 && s.allocated > s.maxAlloc {
		s.outOfMemory = true
		return fmt.Errorf("code_mode exceeded %d MB allocation cap", s.maxAlloc/(1024*1024))
	}
	return nil
}

func numericList(v starlark.Value) ([]float64, error) {
	switch t := v.(type) {
	case *starlark.List:
		out := make([]float64, 0, t.Len())
		iter := t.Iterate()
		defer iter.Done()
		var item starlark.Value
		for iter.Next(&item) {
			n, err := starlarkFloat(item)
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, nil
	case starlark.Tuple:
		out := make([]float64, 0, t.Len())
		for i := 0; i < t.Len(); i++ {
			n, err := starlarkFloat(t.Index(i))
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected a list of numbers")
	}
}

func starlarkFloat(v starlark.Value) (float64, error) {
	switch t := v.(type) {
	case starlark.Int:
		i, ok := t.Int64()
		if !ok {
			return 0, fmt.Errorf("integer overflow")
		}
		return float64(i), nil
	case starlark.Float:
		f := float64(t)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, fmt.Errorf("NaN and Inf are refused")
		}
		return f, nil
	case starlark.NoneType:
		return 0, fmt.Errorf("null values are refused; missing data is not zero")
	default:
		return 0, fmt.Errorf("non-numeric value %s", v.Type())
	}
}

func (s *evalState) unpackSeries(name string, args starlark.Tuple, kwargs []starlark.Tuple) ([]float64, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs(name, args, kwargs, "xs", &series); err != nil {
		return nil, err
	}
	xs, err := numericList(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargeRows(len(xs)); err != nil {
		return nil, err
	}
	return xs, nil
}

func (s *evalState) statCount(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("count", args, kwargs)
	if err != nil {
		return nil, err
	}
	return starlark.MakeInt(len(xs)), nil
}

// statSum is the global sum. Starlark has none, and models expect one.
func (s *evalState) statSum(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("sum", args, kwargs)
	if err != nil {
		return nil, err
	}
	total := 0.0
	for _, x := range xs {
		total += x
	}
	return starlark.Float(total), nil
}

func (s *evalState) statMean(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("mean", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) == 0 {
		return nil, fmt.Errorf("mean requires at least one value")
	}
	return starlark.Float(meanFloat(xs)), nil
}

func (s *evalState) statMedian(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("median", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) == 0 {
		return nil, fmt.Errorf("median requires at least one value")
	}
	return starlark.Float(medianFloat(xs)), nil
}

func (s *evalState) statVariance(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("variance", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("variance requires at least two values")
	}
	return starlark.Float(varianceFloat(xs)), nil
}

func (s *evalState) statStdev(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("stdev", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("stdev requires at least two values")
	}
	return starlark.Float(math.Sqrt(varianceFloat(xs))), nil
}

func (s *evalState) statQuantile(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	var q float64
	if err := starlark.UnpackArgs("quantile", args, kwargs, "xs", &series, "q", &q); err != nil {
		return nil, err
	}
	xs, err := numericList(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargeRows(len(xs)); err != nil {
		return nil, err
	}
	if len(xs) == 0 {
		return nil, fmt.Errorf("quantile requires at least one value")
	}
	if q < 0 || q > 1 || math.IsNaN(q) {
		return nil, fmt.Errorf("quantile q must be between 0 and 1")
	}
	return starlark.Float(quantileFloat(xs, q)), nil
}

func (s *evalState) statQuantiles(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	var qs starlark.Value
	if err := starlark.UnpackArgs("quantiles", args, kwargs, "xs", &series, "qs?", &qs); err != nil {
		return nil, err
	}
	xs, err := numericList(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargeRows(len(xs)); err != nil {
		return nil, err
	}
	if len(xs) == 0 {
		return nil, fmt.Errorf("quantiles requires at least one value")
	}
	want := []float64{0.25, 0.5, 0.75}
	if qs != nil && qs != starlark.None {
		want, err = numericList(qs)
		if err != nil {
			return nil, err
		}
	}
	out := make([]starlark.Value, 0, len(want))
	for _, q := range want {
		if q < 0 || q > 1 {
			return nil, fmt.Errorf("quantile q must be between 0 and 1")
		}
		out = append(out, starlark.Float(quantileFloat(xs, q)))
	}
	return starlark.NewList(out), nil
}

func (s *evalState) pairSeries(name string, args starlark.Tuple, kwargs []starlark.Tuple) ([]float64, []float64, error) {
	var left, right starlark.Value
	if err := starlark.UnpackArgs(name, args, kwargs, "xs", &left, "ys", &right); err != nil {
		return nil, nil, err
	}
	xs, err := numericList(left)
	if err != nil {
		return nil, nil, err
	}
	ys, err := numericList(right)
	if err != nil {
		return nil, nil, err
	}
	if len(xs) != len(ys) {
		return nil, nil, fmt.Errorf("%s inputs must have the same length", name)
	}
	if err := s.chargeRows(len(xs) + len(ys)); err != nil {
		return nil, nil, err
	}
	return xs, ys, nil
}

func (s *evalState) statCovariance(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.pairSeries("covariance", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("covariance requires at least two pairs")
	}
	return starlark.Float(covarianceFloat(xs, ys)), nil
}

func (s *evalState) statCorrelation(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.pairSeries("correlation", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("correlation requires at least two pairs")
	}
	r, ok := pearsonFloat(xs, ys)
	if !ok {
		return nil, fmt.Errorf("correlation is undefined for a constant series")
	}
	return starlark.Float(r), nil
}

func (s *evalState) statSpearman(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.pairSeries("spearman", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("spearman requires at least two pairs")
	}
	r, ok := pearsonFloat(rankFloat(xs), rankFloat(ys))
	if !ok {
		return nil, fmt.Errorf("spearman is undefined for a constant series")
	}
	return starlark.Float(r), nil
}

func (s *evalState) statZScore(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	var x float64
	if err := starlark.UnpackArgs("zscore", args, kwargs, "x", &x, "xs", &series); err != nil {
		return nil, err
	}
	xs, err := numericList(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargeRows(len(xs)); err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("zscore requires at least two values")
	}
	sd := math.Sqrt(varianceFloat(xs))
	if sd == 0 {
		return nil, fmt.Errorf("zscore is undefined when stdev is zero")
	}
	return starlark.Float((x - meanFloat(xs)) / sd), nil
}

func (s *evalState) statZScores(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("zscores", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("zscores requires at least two values")
	}
	sd := math.Sqrt(varianceFloat(xs))
	if sd == 0 {
		return nil, fmt.Errorf("zscores is undefined when stdev is zero")
	}
	m := meanFloat(xs)
	out := make([]starlark.Value, len(xs))
	for i, x := range xs {
		out[i] = starlark.Float((x - m) / sd)
	}
	return starlark.NewList(out), nil
}

func (s *evalState) statTrend(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.pairSeries("trend", args, kwargs)
	if err != nil {
		return nil, err
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("trend requires at least two pairs")
	}
	slope, intercept, ok := linearFloat(xs, ys)
	if !ok {
		return nil, fmt.Errorf("trend is undefined for a constant x series")
	}
	dict := starlark.NewDict(3)
	_ = dict.SetKey(starlark.String("slope"), starlark.Float(slope))
	_ = dict.SetKey(starlark.String("intercept"), starlark.Float(intercept))
	r, rok := pearsonFloat(xs, ys)
	if rok {
		_ = dict.SetKey(starlark.String("r"), starlark.Float(r))
	}
	return dict, nil
}

func (s *evalState) statGroupBy(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var rows starlark.Value
	var key, measure, agg string
	if err := starlark.UnpackArgs("group_by", args, kwargs, "rows", &rows, "key", &key, "measure?", &measure, "agg?", &agg); err != nil {
		return nil, err
	}
	list, ok := rows.(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("group_by rows must be a list")
	}
	if err := s.chargeRows(list.Len()); err != nil {
		return nil, err
	}
	if agg == "" {
		agg = "mean"
	}
	groups := map[string][]float64{}
	counts := map[string]int{}
	iter := list.Iterate()
	defer iter.Done()
	var item starlark.Value
	for iter.Next(&item) {
		dict, ok := item.(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("group_by rows must be objects")
		}
		kv, found, err := dict.Get(starlark.String(key))
		if err != nil || !found {
			return nil, fmt.Errorf("group_by key %s is missing", key)
		}
		keyValue, err := s.fromStarlark(kv)
		if err != nil {
			return nil, fmt.Errorf("group_by key %s: %w", key, err)
		}
		label := fmt.Sprint(keyValue)
		counts[label]++
		if measure == "" {
			continue
		}
		mv, found, err := dict.Get(starlark.String(measure))
		if err != nil || !found || mv == starlark.None {
			return nil, fmt.Errorf("group_by measure %s is missing; missing values are not zero", measure)
		}
		n, err := starlarkFloat(mv)
		if err != nil {
			return nil, err
		}
		groups[label] = append(groups[label], n)
	}
	out := starlark.NewDict(len(counts))
	for label, n := range counts {
		var value starlark.Value = starlark.MakeInt(n)
		if measure != "" {
			xs := groups[label]
			switch strings.ToLower(agg) {
			case "count":
				value = starlark.MakeInt(len(xs))
			case "sum":
				sum := 0.0
				for _, x := range xs {
					sum += x
				}
				value = starlark.Float(sum)
			case "min":
				value = starlark.Float(minFloat(xs))
			case "max":
				value = starlark.Float(maxFloat(xs))
			case "median":
				value = starlark.Float(medianFloat(xs))
			default:
				if len(xs) == 0 {
					return nil, fmt.Errorf("group_by mean requires values")
				}
				value = starlark.Float(meanFloat(xs))
			}
		}
		if err := out.SetKey(starlark.String(label), value); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *evalState) statSignTest(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.pairSeries("sign_test", args, kwargs)
	if err != nil {
		return nil, err
	}
	pos, neg := 0, 0
	for i := range xs {
		switch {
		case xs[i] > ys[i]:
			pos++
		case xs[i] < ys[i]:
			neg++
		}
	}
	changed := pos + neg
	p := learning.TwoSidedBinomial(pos, neg)
	dict := starlark.NewDict(4)
	_ = dict.SetKey(starlark.String("positive"), starlark.MakeInt(pos))
	_ = dict.SetKey(starlark.String("negative"), starlark.MakeInt(neg))
	_ = dict.SetKey(starlark.String("n"), starlark.MakeInt(changed))
	_ = dict.SetKey(starlark.String("p_value"), starlark.Float(p))
	return dict, nil
}

func (s *evalState) statBinomial(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var k, n int
	if err := starlark.UnpackArgs("binomial", args, kwargs, "k", &k, "n", &n); err != nil {
		return nil, err
	}
	if n < 0 || k < 0 || k > n {
		return nil, fmt.Errorf("binomial requires 0 <= k <= n")
	}
	if err := s.chargeRows(n); err != nil {
		return nil, err
	}
	return starlark.Float(learning.BinomialTail(k, n)), nil
}

func (s *evalState) unpackPair(name string, args starlark.Tuple, kwargs []starlark.Tuple) ([]float64, []float64, error) {
	var left, right starlark.Value
	if err := starlark.UnpackArgs(name, args, kwargs, "xs", &left, "ys", &right); err != nil {
		return nil, nil, err
	}
	got, err := s.billedNumbers(0, left, right)
	if err != nil {
		return nil, nil, err
	}
	return got[0], got[1], nil
}

func (s *evalState) statWelchT(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.unpackPair("welch_t", args, kwargs)
	if err != nil {
		return nil, err
	}
	return starlark.Float(learning.WelchTTest(xs, ys)), nil
}

func (s *evalState) statMannWhitney(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.unpackPair("mann_whitney", args, kwargs)
	if err != nil {
		return nil, err
	}
	return starlark.Float(learning.MannWhitneyU(xs, ys)), nil
}

func (s *evalState) statPermutation(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var left, right starlark.Value
	nPerm := learning.DefaultPermutations
	seed := 0
	if err := starlark.UnpackArgs("permutation", args, kwargs, "xs", &left, "ys", &right, "n_perm?", &nPerm, "seed?", &seed); err != nil {
		return nil, err
	}
	if nPerm < 0 {
		return nil, fmt.Errorf("permutation: n_perm must not be negative")
	}
	if nPerm == 0 {
		nPerm = learning.DefaultPermutations
	}
	nPerm = min(nPerm, learning.MaxPermutations)
	got, err := s.billedNumbers(0, left, right)
	if err != nil {
		return nil, err
	}
	xs, ys := got[0], got[1]
	if err := s.chargePattern(0, nPerm*(len(xs)+len(ys))); err != nil {
		return nil, err
	}
	return starlark.Float(learning.PermutationMeanDiff(xs, ys, nPerm, int64(seed))), nil
}

func (s *evalState) statFisherExact(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var a, b, c, d int
	if err := starlark.UnpackArgs("fisher_exact", args, kwargs, "a", &a, "b", &b, "c", &c, "d", &d); err != nil {
		return nil, err
	}
	const maxCount = 1 << 28
	for _, n := range []int{a, b, c, d} {
		if n < 0 || n > maxCount {
			return nil, fmt.Errorf("fisher_exact counts must be between 0 and %d", maxCount)
		}
	}
	// The test walks every table with the same margins, and first adds one log
	// term for each count in the smaller side of every margin.
	terms := min(a, d) + min(b, c) + min(a, b) + min(c, d) + min(a+c, b+d) + 1
	if err := s.chargePattern(0, terms*8); err != nil {
		return nil, err
	}
	return starlark.Float(learning.FisherExactTwoSided(a, b, c, d)), nil
}

func (s *evalState) unpackPValues(name string, args starlark.Tuple, kwargs []starlark.Tuple) ([]float64, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs(name, args, kwargs, "ps", &series); err != nil {
		return nil, err
	}
	got, err := s.billedNumbers(0, series)
	if err != nil {
		return nil, err
	}
	return got[0], nil
}

func floatListValue(xs []float64) *starlark.List {
	items := make([]starlark.Value, len(xs))
	for i, x := range xs {
		items[i] = starlark.Float(x)
	}
	return starlark.NewList(items)
}

func (s *evalState) statBH(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	ps, err := s.unpackPValues("bh", args, kwargs)
	if err != nil {
		return nil, err
	}
	return floatListValue(learning.AdjustPValues(ps, "benjamini_hochberg")), nil
}

func (s *evalState) statBY(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	ps, err := s.unpackPValues("benjamini_yekutieli", args, kwargs)
	if err != nil {
		return nil, err
	}
	return floatListValue(learning.AdjustPValues(ps, "benjamini_yekutieli")), nil
}

func (s *evalState) statCohensD(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.unpackPair("cohens_d", args, kwargs)
	if err != nil {
		return nil, err
	}
	return starlark.Float(learning.CohenD(xs, ys)), nil
}

func (s *evalState) statCliffsDelta(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, ys, err := s.unpackPair("cliffs_delta", args, kwargs)
	if err != nil {
		return nil, err
	}
	if err := s.chargePattern(0, len(xs)*len(ys)); err != nil {
		return nil, err
	}
	return starlark.Float(learning.CliffsDelta(xs, ys)), nil
}

func (s *evalState) statPToE(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p float64
	if err := starlark.UnpackArgs("p_to_e", args, kwargs, "p", &p); err != nil {
		return nil, err
	}
	return starlark.Float(learning.PToE(p)), nil
}

func (s *evalState) statEBH(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	alpha := learning.DefaultAlpha
	if err := starlark.UnpackArgs("e_bh", args, kwargs, "ps", &series, "alpha?", &alpha); err != nil {
		return nil, err
	}
	got, err := s.billedNumbers(0, series)
	if err != nil {
		return nil, err
	}
	ps := got[0]
	mask := learning.EBHFromP(ps, alpha)
	items := make([]starlark.Value, len(mask))
	for i, hit := range mask {
		items[i] = starlark.Bool(hit)
	}
	return starlark.NewList(items), nil
}

func meanFloat(xs []float64) float64 {
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func medianFloat(xs []float64) float64 {
	cp := append([]float64{}, xs...)
	sort.Float64s(cp)
	n := len(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}

func varianceFloat(xs []float64) float64 {
	m := meanFloat(xs)
	ss := 0.0
	for _, x := range xs {
		d := x - m
		ss += d * d
	}
	return ss / float64(len(xs)-1)
}

func covarianceFloat(xs, ys []float64) float64 {
	mx, my := meanFloat(xs), meanFloat(ys)
	ss := 0.0
	for i := range xs {
		ss += (xs[i] - mx) * (ys[i] - my)
	}
	return ss / float64(len(xs)-1)
}

func pearsonFloat(xs, ys []float64) (float64, bool) {
	dx, dy := 0.0, 0.0
	num := 0.0
	mx, my := meanFloat(xs), meanFloat(ys)
	for i := range xs {
		a, b := xs[i]-mx, ys[i]-my
		num += a * b
		dx += a * a
		dy += b * b
	}
	if dx == 0 || dy == 0 {
		return 0, false
	}
	return num / math.Sqrt(dx*dy), true
}

func rankFloat(xs []float64) []float64 {
	type pair struct {
		v float64
		i int
	}
	items := make([]pair, len(xs))
	for i, v := range xs {
		items[i] = pair{v: v, i: i}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].v < items[j].v })
	ranks := make([]float64, len(xs))
	for i := 0; i < len(items); {
		j := i
		for j+1 < len(items) && items[j+1].v == items[i].v {
			j++
		}
		rank := float64(i+j)/2 + 1
		for k := i; k <= j; k++ {
			ranks[items[k].i] = rank
		}
		i = j + 1
	}
	return ranks
}

func linearFloat(xs, ys []float64) (float64, float64, bool) {
	mx, my := meanFloat(xs), meanFloat(ys)
	num, den := 0.0, 0.0
	for i := range xs {
		dx := xs[i] - mx
		num += dx * (ys[i] - my)
		den += dx * dx
	}
	if den == 0 {
		return 0, 0, false
	}
	slope := num / den
	return slope, my - slope*mx, true
}

func quantileFloat(xs []float64, q float64) float64 {
	cp := append([]float64{}, xs...)
	sort.Float64s(cp)
	if q <= 0 {
		return cp[0]
	}
	if q >= 1 {
		return cp[len(cp)-1]
	}
	pos := q * float64(len(cp)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return cp[lo]
	}
	w := pos - float64(lo)
	return cp[lo]*(1-w) + cp[hi]*w
}

func minFloat(xs []float64) float64 {
	m := xs[0]
	for _, x := range xs[1:] {
		if x < m {
			m = x
		}
	}
	return m
}

func maxFloat(xs []float64) float64 {
	m := xs[0]
	for _, x := range xs[1:] {
		if x > m {
			m = x
		}
	}
	return m
}
