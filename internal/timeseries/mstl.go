package timeseries

import "math"

// Decomposition is an MSTL-style split into trend, seasonal components, and residual.
type Decomposition struct {
	Trend    []float64   `json:"trend"`
	Seasonal []float64   `json:"seasonal"`
	Residual []float64   `json:"residual"`
	Periods  []int       `json:"periods"`
	Strength float64     `json:"strength"`
	N        int         `json:"n"`
	Seasons  [][]float64 `json:"-"`
}

// DetectPeriods returns up to maxPeriods dominant seasonal periods from autocorrelation.
func DetectPeriods(values []float64, maxPeriods int) []int {
	n := len(values)
	if n < 8 {
		return nil
	}
	if maxPeriods <= 0 {
		maxPeriods = 3
	}
	maxLag := n / 2
	if maxLag > 168 {
		maxLag = 168
	}
	mean := Mean(values)
	acf := make([]float64, maxLag+1)
	var denom float64
	for _, v := range values {
		d := v - mean
		denom += d * d
	}
	if denom == 0 {
		return nil
	}
	for lag := 1; lag <= maxLag; lag++ {
		var num float64
		for i := 0; i < n-lag; i++ {
			num += (values[i] - mean) * (values[i+lag] - mean)
		}
		acf[lag] = num / denom
	}
	type peak struct {
		lag int
		v   float64
	}
	var peaks []peak
	for lag := 2; lag < maxLag; lag++ {
		if acf[lag] > acf[lag-1] && acf[lag] >= acf[lag+1] && acf[lag] >= 0.2 {
			peaks = append(peaks, peak{lag: lag, v: acf[lag]})
		}
	}
	// Prefer longer unique periods; drop harmonics of a stronger shorter period.
	for i := 0; i < len(peaks); i++ {
		for j := i + 1; j < len(peaks); j++ {
			if peaks[j].v > peaks[i].v {
				peaks[i], peaks[j] = peaks[j], peaks[i]
			}
		}
	}
	var out []int
	for _, p := range peaks {
		harmonic := false
		for _, kept := range out {
			if p.lag%kept == 0 || kept%p.lag == 0 {
				harmonic = true
				break
			}
		}
		if harmonic {
			continue
		}
		out = append(out, p.lag)
		if len(out) >= maxPeriods {
			break
		}
	}
	return out
}

// MSTL decomposes values with one or more seasonal periods.
func MSTL(values []float64, periods []int) Decomposition {
	n := len(values)
	out := Decomposition{N: n, Trend: make([]float64, n), Seasonal: make([]float64, n), Residual: make([]float64, n)}
	if n == 0 {
		return out
	}
	clean := uniquePeriods(periods, n)
	if len(clean) == 0 {
		clean = DetectPeriods(values, 2)
	}
	if len(clean) == 0 {
		clean = []int{clampPeriod(24, n)}
	}
	out.Periods = clean
	seasonLen := clean[0]
	for _, p := range clean {
		if p > seasonLen {
			seasonLen = p
		}
	}
	trend := movingAverage(values, seasonLen)
	work := make([]float64, n)
	for i := range values {
		work[i] = values[i] - trend[i]
	}
	seasons := make([][]float64, len(clean))
	for iter := 0; iter < 2; iter++ {
		for pi, period := range clean {
			comp := seasonalMeans(work, period)
			seasons[pi] = comp
			for i := range work {
				work[i] = values[i] - trend[i]
				for _, other := range seasons {
					if other == nil {
						continue
					}
					work[i] -= other[i]
				}
				work[i] += comp[i]
			}
			trend = movingAverage(subtractSeasons(values, seasons), seasonLen)
		}
	}
	seasonal := make([]float64, n)
	for _, comp := range seasons {
		for i := range seasonal {
			seasonal[i] += comp[i]
		}
	}
	residual := make([]float64, n)
	detrended := make([]float64, n)
	for i := range values {
		residual[i] = values[i] - trend[i] - seasonal[i]
		detrended[i] = values[i] - trend[i]
		out.Trend[i] = round6(trend[i])
		out.Seasonal[i] = round6(seasonal[i])
		out.Residual[i] = round6(residual[i])
	}
	out.Seasons = seasons
	out.Strength = seasonalStrength(detrended, residual)
	return out
}

func uniquePeriods(periods []int, n int) []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range periods {
		p = clampPeriod(p, n)
		if p < 2 || seen[p] {
			continue
		}
		if n > 0 && p*2 > n && n >= 4 {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func subtractSeasons(values []float64, seasons [][]float64) []float64 {
	out := make([]float64, len(values))
	for i, v := range values {
		out[i] = v
		for _, s := range seasons {
			if s != nil {
				out[i] -= s[i]
			}
		}
	}
	return out
}

func movingAverage(values []float64, period int) []float64 {
	out := make([]float64, len(values))
	half := period / 2
	if half < 1 {
		half = 1
	}
	for i := range values {
		start := i - half
		end := i + half
		if start < 0 {
			start = 0
		}
		if end >= len(values) {
			end = len(values) - 1
		}
		sum := 0.0
		for j := start; j <= end; j++ {
			sum += values[j]
		}
		out[i] = sum / float64(end-start+1)
	}
	return out
}

func seasonalMeans(detrended []float64, period int) []float64 {
	means := make([]float64, period)
	counts := make([]int, period)
	for i, v := range detrended {
		means[i%period] += v
		counts[i%period]++
	}
	for i := range means {
		if counts[i] > 0 {
			means[i] /= float64(counts[i])
		}
	}
	out := make([]float64, len(detrended))
	for i := range detrended {
		out[i] = means[i%period]
	}
	return out
}

func seasonalStrength(detrended, residual []float64) float64 {
	var vr, vd float64
	for i := range residual {
		vr += residual[i] * residual[i]
		vd += detrended[i] * detrended[i]
	}
	if vd == 0 {
		return 0
	}
	s := 1 - vr/vd
	if s < 0 {
		return 0
	}
	return round6(s)
}

func autocorrLag(values []float64, lag int) float64 {
	n := len(values)
	if lag <= 0 || lag >= n {
		return 0
	}
	mean := Mean(values)
	var num, denom float64
	for i := 0; i < n; i++ {
		d := values[i] - mean
		denom += d * d
		if i+lag < n {
			num += d * (values[i+lag] - mean)
		}
	}
	if denom == 0 {
		return 0
	}
	return num / denom
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
