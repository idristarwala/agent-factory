package changepoint

import "math"

// Regime describes a detected segment change without using pack labels.
type Regime struct {
	Index      int     `json:"index"`
	Kind       string  `json:"kind"` // level, slope, seasonality, variance, intermittency
	Effect     float64 `json:"effect"`
	LeftMean   float64 `json:"left_mean"`
	RightMean  float64 `json:"right_mean"`
	Confidence float64 `json:"confidence"`
}

const (
	// A change of slope is reported when it is this many standard errors away
	// from zero. The scan tries many cuts, so it asks for more.
	slopeShiftMin     = 3
	slopeShiftScanMin = 5
)

// ClassifyChange labels a cut by comparing windows on each side.
func ClassifyChange(values []float64, index, period int) Regime {
	n := len(values)
	if index <= 1 || index >= n-1 {
		return Regime{Index: index, Kind: "level"}
	}
	if period < 2 {
		period = 2
	}
	win := period * 2
	if win < 8 {
		win = 8
	}
	leftStart := index - win
	if leftStart < 0 {
		leftStart = 0
	}
	rightEnd := index + win
	if rightEnd > n {
		rightEnd = n
	}
	left := values[leftStart:index]
	right := values[index:rightEnd]
	lm, rm := mean(left), mean(right)
	lv, rv := variance(left), variance(right)
	ls, rs := slope(left), slope(right)
	slopeStat := slopeShift(left, right, period)
	floor := varianceFloor(values)
	corr := seasonalCorr(left, right, leftStart, index, period)
	lz, rz := zeroRate(left), zeroRate(right)
	lseas, rseas := seasonalStrength(left, period), seasonalStrength(right, period)

	kind := "level"
	effect := rm - lm
	conf := math.Abs(effect) / math.Sqrt(lv+rv+floor)

	if math.Abs(rz-lz) >= 0.25 && (lz > 0.3 || rz > 0.3) {
		kind = "intermittency"
		effect = rz - lz
		conf = math.Abs(effect) / 0.25
	} else if lv > 0 && (rv/lv >= 2.2 || lv/math.Max(rv, floor) >= 2.2) {
		kind = "variance"
		effect = rv - lv
		conf = math.Abs(math.Log((rv + floor) / (lv + floor)))
	} else if slopeStat >= slopeShiftScanMin {
		// A clear change of slope comes first: opposite trends also give
		// opposite seasonal shapes.
		kind = "slope"
		effect = rs - ls
		conf = slopeStat / slopeShiftMin
	} else if 1-corr >= 0.8 {
		kind = "seasonality"
		effect = corr
		conf = 1 - effect
	} else if min(len(left), len(right)) >= 2*period && math.Abs(rseas-lseas) >= 0.25 {
		// A shorter window cannot show a season, which is not the same as having none.
		kind = "seasonality"
		effect = rseas - lseas
		conf = math.Abs(effect) / 0.25
	} else if slopeStat >= slopeShiftMin {
		kind = "slope"
		effect = rs - ls
		conf = slopeStat / slopeShiftMin
	}
	if conf > 10 {
		conf = 10
	}
	return Regime{
		Index: index, Kind: kind, Effect: effect,
		LeftMean: lm, RightMean: rm, Confidence: conf,
	}
}

// DetectRegimes runs mean and variance PELT, then scans slope, seasonality,
// and intermittency so a stable-mean series can still change regime.
func DetectRegimes(values []float64, period, maxChanges int) []Regime {
	if maxChanges <= 0 {
		maxChanges = 8
	}
	if period < 2 {
		period = 2
	}
	seen := map[int]bool{}
	var idxs []int
	add := func(points []int) {
		for _, idx := range points {
			if idx <= 0 || idx >= len(values) || seen[idx] {
				continue
			}
			seen[idx] = true
			idxs = append(idxs, idx)
		}
	}
	add(PELT(values, Options{MinSize: max(4, period), Cost: "l2"}).ChangePoints)
	for _, idx := range PELT(values, Options{MinSize: max(6, period), Cost: "var", Penalty: variancePenalty(values)}).ChangePoints {
		reg := ClassifyChange(values, idx, period)
		if reg.Kind == "variance" {
			add([]int{idx})
		}
	}
	for _, kind := range []string{"slope", "seasonality", "intermittency"} {
		for _, idx := range scanFeatureShift(values, period, kind) {
			reg := ClassifyChange(values, idx, period)
			if reg.Kind == kind || (kind == "slope" && math.Abs(reg.Effect) > 0) {
				add([]int{idx})
			}
		}
	}
	var out []Regime
	for _, idx := range idxs {
		out = append(out, ClassifyChange(values, idx, period))
		if len(out) >= maxChanges {
			break
		}
	}
	return out
}

func variancePenalty(values []float64) float64 {
	n := float64(len(values))
	if n < 2 {
		return 8
	}
	return math.Max(12, 6*math.Log(n))
}

func scanFeatureShift(values []float64, period int, kind string) []int {
	n := len(values)
	win := period * 3
	if win < 12 {
		win = 12
	}
	if n < win*2 {
		return nil
	}
	bestIdx, best := -1, 0.0
	step := max(1, period)
	for i := win; i <= n-win; i += step {
		left, right := values[i-win:i], values[i:i+win]
		var delta float64
		switch kind {
		case "slope":
			delta = slopeShift(left, right, period)
			if delta < slopeShiftScanMin {
				continue
			}
		case "seasonality":
			delta = 1 - seasonalCorr(left, right, i-win, i, period)
			if delta < 0.8 {
				continue
			}
		case "intermittency":
			delta = math.Abs(zeroRate(right) - zeroRate(left))
			if delta < 0.3 {
				continue
			}
		}
		if delta > best {
			best, bestIdx = delta, i
		}
	}
	if bestIdx < 0 {
		return nil
	}
	return []int{bestIdx}
}

func slope(values []float64) float64 {
	n := float64(len(values))
	if n < 2 {
		return 0
	}
	var sumX, sumY, sumXY, sumXX float64
	for i, y := range values {
		x := float64(i)
		sumX += x
		sumY += y
		sumXY += x * y
		sumXX += x * x
	}
	den := n*sumXX - sumX*sumX
	if den == 0 {
		return 0
	}
	return (n*sumXY - sumX*sumY) / den
}

// slopeShift is the change of slope between two windows in standard errors, so
// it does not depend on the unit of the series. Windows shorter than one season
// give 0, because part of a season looks like a trend.
func slopeShift(left, right []float64, period int) float64 {
	if min(len(left), len(right)) < max(period, 4) {
		return 0
	}
	diff := math.Abs(slope(right) - slope(left))
	if diff == 0 {
		return 0
	}
	return diff / math.Sqrt(slopeVariance(left)+slopeVariance(right))
}

func slopeVariance(values []float64) float64 {
	n := float64(len(values))
	b, m, mid := slope(values), mean(values), (n-1)/2
	sse := 0.0
	for i, v := range values {
		d := v - m - b*(float64(i)-mid)
		sse += d * d
	}
	return math.Max(sse/(n-2), varianceFloor(values)) * 12 / (n * (n*n - 1))
}

func zeroRate(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	z := 0
	for _, v := range values {
		if v == 0 {
			z++
		}
	}
	return float64(z) / float64(len(values))
}

// seasonalCorr compares the seasonal shape of two windows. Each window starts
// at its own place in the season, so both are read by their position in the
// series.
func seasonalCorr(left, right []float64, leftStart, rightStart, period int) float64 {
	if period < 2 || len(left) < period || len(right) < period {
		return 1
	}
	a := seasonalProfile(left, leftStart, period)
	b := seasonalProfile(right, rightStart, period)
	var num, da, db float64
	ma, mb := mean(a), mean(b)
	for i := 0; i < period; i++ {
		xa, xb := a[i]-ma, b[i]-mb
		num += xa * xb
		da += xa * xa
		db += xb * xb
	}
	if da == 0 || db == 0 {
		return 1
	}
	return num / math.Sqrt(da*db)
}

func seasonalProfile(values []float64, start, period int) []float64 {
	means := make([]float64, period)
	counts := make([]int, period)
	for i, v := range values {
		means[(start+i)%period] += v
		counts[(start+i)%period]++
	}
	for i := range means {
		if counts[i] > 0 {
			means[i] /= float64(counts[i])
		}
	}
	return means
}

func seasonalStrength(values []float64, period int) float64 {
	if period < 2 || len(values) < period*2 {
		return 0
	}
	means := make([]float64, period)
	counts := make([]int, period)
	m := mean(values)
	for i, v := range values {
		means[i%period] += v - m
		counts[i%period]++
	}
	for i := range means {
		if counts[i] > 0 {
			means[i] /= float64(counts[i])
		}
	}
	var vs, vr float64
	for i, v := range values {
		s := means[i%period]
		vs += s * s
		d := (v - m) - s
		vr += d * d
	}
	if vs+vr == 0 {
		return 0
	}
	return vs / (vs + vr)
}
