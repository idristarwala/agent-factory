package forecast

import (
	"fmt"
	"math"
	"sort"
)

// Forecast is a labeled point and quantile forecast.
type Forecast struct {
	Engine    string               `json:"engine"`
	Model     string               `json:"model"`
	Horizon   int                  `json:"horizon"`
	Point     []float64            `json:"point"`
	Quantiles map[string][]float64 `json:"quantiles"`
	// QuantileMethod says what the quantiles were measured on.
	QuantileMethod string             `json:"quantile_method,omitempty"`
	Period         int                `json:"period"`
	Periods        []int              `json:"periods,omitempty"`
	Fallback       bool               `json:"fallback"`
	FallbackNote   string             `json:"fallback_note,omitempty"`
	Selected       string             `json:"selected,omitempty"`
	Reason         string             `json:"selection_reason,omitempty"`
	Scores         map[string]float64 `json:"scores,omitempty"`
}

// DetectPeriod finds the dominant seasonal period by autocorrelation.
func DetectPeriod(values []float64) int {
	n := len(values)
	if n < 8 {
		return 1
	}
	maxLag := n / 2
	if maxLag > 60 {
		maxLag = 60
	}
	bestLag, best := 1, -1.0
	m := mean(values)
	var denom float64
	for _, v := range values {
		d := v - m
		denom += d * d
	}
	if denom == 0 {
		return 1
	}
	for lag := 2; lag <= maxLag; lag++ {
		var num float64
		for i := lag; i < n; i++ {
			num += (values[i] - m) * (values[i-lag] - m)
		}
		acf := num / denom
		if acf > best {
			best = acf
			bestLag = lag
		}
	}
	if best < 0.2 {
		return 1
	}
	return bestLag
}

// DetectPeriods returns up to two seasonal periods for multi-seasonality.
func DetectPeriods(values []float64) []int {
	p1 := DetectPeriod(values)
	if p1 <= 1 {
		return []int{1}
	}
	n := len(values)
	maxLag := n / 2
	if maxLag > 90 {
		maxLag = 90
	}
	m := mean(values)
	var denom float64
	for _, v := range values {
		d := v - m
		denom += d * d
	}
	bestLag, best := 1, -1.0
	for lag := 2; lag <= maxLag; lag++ {
		if lag == p1 || lag%p1 == 0 || p1%lag == 0 {
			continue
		}
		var num float64
		for i := lag; i < n; i++ {
			num += (values[i] - m) * (values[i-lag] - m)
		}
		acf := 0.0
		if denom > 0 {
			acf = num / denom
		}
		if acf > best {
			best = acf
			bestLag = lag
		}
	}
	if best >= 0.2 && bestLag > 1 {
		out := []int{p1, bestLag}
		sort.Ints(out)
		return out
	}
	return []int{p1}
}

// SeasonalNaive repeats the last season.
func SeasonalNaive(history []float64, horizon, period int) []float64 {
	if horizon <= 0 {
		return nil
	}
	if len(history) == 0 {
		return make([]float64, horizon)
	}
	if period < 1 {
		period = 1
	}
	out := make([]float64, horizon)
	for h := 0; h < horizon; h++ {
		idx := len(history) - period + (h % period)
		if idx < 0 {
			idx = len(history) - 1
		}
		out[h] = history[idx]
	}
	return out
}

// HoltWinters is additive Holt-Winters (Go fallback, not statsforecast AutoETS).
func HoltWinters(history []float64, horizon, period int) []float64 {
	n := len(history)
	if n == 0 {
		return make([]float64, horizon)
	}
	if period < 2 || n < period*2 {
		return holtLinear(history, horizon)
	}
	alpha, beta, gamma := 0.3, 0.05, 0.2
	season := make([]float64, period)
	avg := mean(history[:period])
	for i := 0; i < period; i++ {
		season[i] = history[i] - avg
	}
	level := avg
	trend := (mean(history[period:min(n, period*2)]) - avg) / float64(period)
	for i := 0; i < n; i++ {
		s := season[i%period]
		prev := level
		level = alpha*(history[i]-s) + (1-alpha)*(level+trend)
		trend = beta*(level-prev) + (1-beta)*trend
		season[i%period] = gamma*(history[i]-level) + (1-gamma)*s
	}
	out := make([]float64, horizon)
	for h := 1; h <= horizon; h++ {
		out[h-1] = level + float64(h)*trend + season[(n+h-1)%period]
	}
	return out
}

func holtLinear(history []float64, horizon int) []float64 {
	if len(history) == 0 {
		return make([]float64, horizon)
	}
	alpha, beta := 0.4, 0.2
	level := history[0]
	trend := 0.0
	if len(history) > 1 {
		trend = history[1] - history[0]
	}
	for _, v := range history[1:] {
		prev := level
		level = alpha*v + (1-alpha)*(level+trend)
		trend = beta*(level-prev) + (1-beta)*trend
	}
	out := make([]float64, horizon)
	for h := 1; h <= horizon; h++ {
		out[h-1] = level + float64(h)*trend
	}
	return out
}

// Theta is the classic Theta method (Go fallback, not AutoTheta).
func Theta(history []float64, horizon int) []float64 {
	n := len(history)
	if n == 0 {
		return make([]float64, horizon)
	}
	// Linear trend (theta=0) plus SES on theta=2 line.
	slope, intercept := linearFit(history)
	theta2 := make([]float64, n)
	for i := 0; i < n; i++ {
		trend := intercept + slope*float64(i)
		theta2[i] = 2*history[i] - trend
	}
	ses := sesForecast(theta2, horizon, 0.5)
	out := make([]float64, horizon)
	for h := 0; h < horizon; h++ {
		trend := intercept + slope*float64(n+h)
		out[h] = 0.5 * (trend + ses[h])
	}
	return out
}

func linearFit(history []float64) (slope, intercept float64) {
	n := float64(len(history))
	if n < 2 {
		if len(history) == 1 {
			return 0, history[0]
		}
		return 0, 0
	}
	var sumX, sumY, sumXY, sumXX float64
	for i, y := range history {
		x := float64(i)
		sumX += x
		sumY += y
		sumXY += x * y
		sumXX += x * x
	}
	den := n*sumXX - sumX*sumX
	if den == 0 {
		return 0, mean(history)
	}
	slope = (n*sumXY - sumX*sumY) / den
	intercept = (sumY - slope*sumX) / n
	return slope, intercept
}

func sesForecast(history []float64, horizon int, alpha float64) []float64 {
	if len(history) == 0 {
		return make([]float64, horizon)
	}
	level := history[0]
	for _, v := range history[1:] {
		level = alpha*v + (1-alpha)*level
	}
	out := make([]float64, horizon)
	for i := range out {
		out[i] = level
	}
	return out
}

// AutoARIMALite fits a small ARIMA(p,d,0) grid. Labeled go-fallback-arima.
func AutoARIMALite(history []float64, horizon int) []float64 {
	if len(history) < 4 {
		return holtLinear(history, horizon)
	}
	bestAIC := math.Inf(1)
	bestP, bestD := 1, 0
	for _, d := range []int{0, 1} {
		series := history
		if d == 1 {
			series = difference(history)
		}
		for p := 0; p <= 2; p++ {
			aic := arAIC(series, p)
			if aic < bestAIC {
				bestAIC = aic
				bestP, bestD = p, d
			}
		}
	}
	return arimaForecast(history, horizon, bestP, bestD)
}

func difference(history []float64) []float64 {
	if len(history) < 2 {
		return nil
	}
	out := make([]float64, len(history)-1)
	for i := 1; i < len(history); i++ {
		out[i-1] = history[i] - history[i-1]
	}
	return out
}

func arAIC(series []float64, p int) float64 {
	n := len(series)
	if n <= p+2 {
		return math.Inf(1)
	}
	coef, intercept, sse := fitAR(series, p)
	_ = coef
	_ = intercept
	k := float64(p + 1)
	if sse <= 0 {
		sse = 1e-12
	}
	return float64(n)*math.Log(sse/float64(n)) + 2*k
}

func fitAR(series []float64, p int) ([]float64, float64, float64) {
	n := len(series)
	if p <= 0 {
		m := mean(series)
		sse := 0.0
		for _, v := range series {
			d := v - m
			sse += d * d
		}
		return nil, m, sse
	}
	rows := n - p
	// Normal equations for [1, y_{t-1}..y_{t-p}]
	dim := p + 1
	xtx := make([][]float64, dim)
	xty := make([]float64, dim)
	for i := range xtx {
		xtx[i] = make([]float64, dim)
	}
	for t := p; t < n; t++ {
		x := make([]float64, dim)
		x[0] = 1
		for j := 1; j <= p; j++ {
			x[j] = series[t-j]
		}
		y := series[t]
		for i := 0; i < dim; i++ {
			xty[i] += x[i] * y
			for j := 0; j < dim; j++ {
				xtx[i][j] += x[i] * x[j]
			}
		}
	}
	_ = rows
	beta := solveLinear(xtx, xty)
	sse := 0.0
	for t := p; t < n; t++ {
		pred := beta[0]
		for j := 1; j <= p; j++ {
			pred += beta[j] * series[t-j]
		}
		d := series[t] - pred
		sse += d * d
	}
	coef := append([]float64{}, beta[1:]...)
	return coef, beta[0], sse
}

func arimaForecast(history []float64, horizon, p, d int) []float64 {
	series := copyFloats(history)
	work := series
	if d == 1 {
		work = difference(series)
	}
	coef, intercept, _ := fitAR(work, p)
	outDiff := make([]float64, horizon)
	buf := copyFloats(work)
	for h := 0; h < horizon; h++ {
		pred := intercept
		for j := 1; j <= p && j <= len(buf); j++ {
			if j-1 < len(coef) {
				pred += coef[j-1] * buf[len(buf)-j]
			}
		}
		outDiff[h] = pred
		buf = append(buf, pred)
	}
	if d == 0 {
		return outDiff
	}
	out := make([]float64, horizon)
	last := history[len(history)-1]
	for h := 0; h < horizon; h++ {
		last += outDiff[h]
		out[h] = last
	}
	return out
}

// MSTL extracts multiple seasonal periods then forecasts seasonally adjusted Holt.
func MSTL(history []float64, horizon int, periods []int) []float64 {
	if len(periods) == 0 {
		periods = DetectPeriods(history)
	}
	resid := copyFloats(history)
	// Each period keeps its own profile, so a forecast step adds it once and
	// at that period's phase.
	seen := map[int]bool{}
	var components [][]float64
	for _, p := range periods {
		if p < 2 || len(history) < p*2 || seen[p] {
			continue
		}
		comp := seasonalMeans(resid, p)
		for i := range resid {
			resid[i] -= comp[i]
		}
		seen[p] = true
		components = append(components, comp[:p])
	}
	base := holtLinear(resid, horizon)
	out := make([]float64, horizon)
	n := len(history)
	for h := 0; h < horizon; h++ {
		s := 0.0
		for _, c := range components {
			s += c[(n+h)%len(c)]
		}
		out[h] = base[h] + s
	}
	return out
}

func seasonalMeans(values []float64, period int) []float64 {
	means := make([]float64, period)
	counts := make([]int, period)
	for i, v := range values {
		means[i%period] += v
		counts[i%period]++
	}
	for i := range means {
		if counts[i] > 0 {
			means[i] /= float64(counts[i])
		}
	}
	out := make([]float64, len(values))
	mu := mean(means)
	for i := range values {
		out[i] = means[i%period] - mu
	}
	return out
}

func residualQuantiles(history, point []float64, qs []float64) map[string][]float64 {
	sigma := stdev(history)
	if sigma == 0 {
		sigma = 1
	}
	// Use in-sample naive residual scale.
	if len(history) > 2 {
		resid := make([]float64, 0, len(history)-1)
		for i := 1; i < len(history); i++ {
			resid = append(resid, history[i]-history[i-1])
		}
		if s := stdev(resid); s > 0 {
			sigma = s
		}
	}
	out := map[string][]float64{}
	for _, q := range qs {
		z := invNorm(q)
		row := make([]float64, len(point))
		for i, p := range point {
			row[i] = p + z*sigma*math.Sqrt(float64(i+1))
		}
		out[fmt.Sprintf("%.2f", q)] = row
	}
	return out
}

func invNorm(p float64) float64 {
	// Acklam approximation.
	if p <= 0 {
		return -8
	}
	if p >= 1 {
		return 8
	}
	a := []float64{-3.969683028665376e+01, 2.209460984245205e+02, -2.759285104469687e+02, 1.383577518672690e+02, -3.066479806614716e+01, 2.506628277459239e+00}
	b := []float64{-5.447609879822406e+01, 1.615858368580409e+02, -1.556989798598866e+02, 6.680131188771972e+01, -1.328068155288572e+01}
	c := []float64{-7.784894002430293e-03, -3.223964580411365e-01, -2.400758277161838e+00, -2.549732539343734e+00, 4.374664141464968e+00, 2.938163982698783e+00}
	d := []float64{7.784695709041462e-03, 3.224671290700398e-01, 2.445134137142996e+00, 3.754408661907416e+00}
	plow := 0.02425
	if p < plow {
		q := math.Sqrt(-2 * math.Log(p))
		return (((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	}
	if p > 1-plow {
		q := math.Sqrt(-2 * math.Log(1-p))
		return -(((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	}
	q := p - 0.5
	r := q * q
	return (((((a[0]*r+a[1])*r+a[2])*r+a[3])*r+a[4])*r + a[5]) * q / (((((b[0]*r+b[1])*r+b[2])*r+b[3])*r+b[4])*r + 1)
}

func solveLinear(a [][]float64, b []float64) []float64 {
	n := len(b)
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = append(append([]float64{}, a[i]...), b[i])
	}
	for i := 0; i < n; i++ {
		piv := i
		for r := i + 1; r < n; r++ {
			if math.Abs(m[r][i]) > math.Abs(m[piv][i]) {
				piv = r
			}
		}
		m[i], m[piv] = m[piv], m[i]
		if math.Abs(m[i][i]) < 1e-12 {
			m[i][i] = 1e-12
		}
		for r := 0; r < n; r++ {
			if r == i {
				continue
			}
			f := m[r][i] / m[i][i]
			for c := i; c <= n; c++ {
				m[r][c] -= f * m[i][c]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = m[i][n] / m[i][i]
	}
	return out
}

func parseQuantiles(raw any) []float64 {
	if raw == nil {
		return []float64{0.1, 0.5, 0.9}
	}
	switch v := raw.(type) {
	case []any:
		out := make([]float64, 0, len(v))
		for _, item := range v {
			f, err := toFloat(item)
			if err == nil && f > 0 && f < 1 {
				out = append(out, f)
			}
		}
		if len(out) == 0 {
			return []float64{0.1, 0.5, 0.9}
		}
		return out
	default:
		return []float64{0.1, 0.5, 0.9}
	}
}
