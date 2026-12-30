package forecast

import (
	"fmt"
	"math"
	"sort"
)

// IntervalForecast is a calibrated interval path.
type IntervalForecast struct {
	Engine   string    `json:"engine"`
	Method   string    `json:"method"`
	Alpha    float64   `json:"alpha"`
	Point    []float64 `json:"point"`
	Lo       []float64 `json:"lo"`
	Hi       []float64 `json:"hi"`
	Coverage float64   `json:"empirical_coverage,omitempty"`
	Width    float64   `json:"mean_width,omitempty"`
	Winkler  float64   `json:"winkler,omitempty"`
	Fallback bool      `json:"fallback"`
}

// SplitConformal wraps any point forecast using calibration residuals.
func SplitConformal(point, calibActual, calibPred []float64, alpha float64) IntervalForecast {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	scores := absResiduals(calibActual, calibPred)
	q := conformalQuantile(scores, alpha)
	return applyWidth(point, q, alpha, "split_conformal")
}

func conformalQuantile(scores []float64, alpha float64) float64 {
	n := len(scores)
	if n == 0 {
		return 0
	}
	// Finite-sample split conformal: ceil((n+1)*(1-alpha))/n
	level := math.Ceil(float64(n+1)*(1-alpha)) / float64(n)
	if level > 1 {
		level = 1
	}
	return quantile(scores, level)
}

// EnbPI uses a sliding residual window (ensemble batch PI, sequential form).
func EnbPI(point, calibActual, calibPred []float64, alpha float64) IntervalForecast {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	scores := absResiduals(calibActual, calibPred)
	if len(scores) > 32 {
		scores = scores[len(scores)-32:]
	}
	q := conformalQuantile(scores, alpha)
	return applyWidth(point, q, alpha, "enbpi")
}

// AdaptiveConformal updates alpha online from realized coverage.
func AdaptiveConformal(point, actual, lo0, hi0 []float64, alpha, gamma float64) IntervalForecast {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	if gamma <= 0 {
		gamma = 0.05
	}
	n := len(point)
	lo := make([]float64, n)
	hi := make([]float64, n)
	a := alpha
	width := 0.0
	if len(lo0) == n && len(hi0) == n {
		for i := 0; i < n; i++ {
			width += (hi0[i] - lo0[i]) / 2
		}
		width /= float64(n)
	}
	if width <= 0 {
		width = 1
	}
	for i := 0; i < n; i++ {
		scale := math.Max(0.2, a/alpha) // keep a floor
		_ = scale
		w := width * (alpha / math.Max(a, 1e-3))
		lo[i] = point[i] - w
		hi[i] = point[i] + w
		if i < len(actual) {
			err := 0.0
			if actual[i] < lo[i] || actual[i] > hi[i] {
				err = 1
			}
			a = a + gamma*(alpha-err)
			if a < 0.01 {
				a = 0.01
			}
			if a > 0.5 {
				a = 0.5
			}
		}
	}
	out := IntervalForecast{Engine: EngineGoFallback, Method: "aci", Alpha: alpha, Point: point, Lo: lo, Hi: hi, Fallback: true}
	if len(actual) > 0 {
		out.Coverage = Coverage(actual, lo, hi)
		out.Width = meanWidth(lo, hi)
		out.Winkler = Winkler(actual, lo, hi, alpha)
	}
	return out
}

// GaussianInterval is the uncalibrated residual-normal baseline.
func GaussianInterval(point, history []float64, alpha float64) IntervalForecast {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	sigma := stdev(history)
	if sigma == 0 {
		sigma = 1
	}
	z := math.Abs(invNorm(1 - alpha/2))
	n := len(point)
	lo := make([]float64, n)
	hi := make([]float64, n)
	for i := 0; i < n; i++ {
		w := z * sigma * math.Sqrt(float64(i+1))
		lo[i] = point[i] - w
		hi[i] = point[i] + w
	}
	return IntervalForecast{Engine: EngineGoFallback, Method: "gaussian", Alpha: alpha, Point: point, Lo: lo, Hi: hi, Fallback: true}
}

func applyWidth(point []float64, q, alpha float64, method string) IntervalForecast {
	lo := make([]float64, len(point))
	hi := make([]float64, len(point))
	for i, p := range point {
		lo[i] = p - q
		hi[i] = p + q
	}
	return IntervalForecast{Engine: EngineGoFallback, Method: method, Alpha: alpha, Point: point, Lo: lo, Hi: hi, Fallback: true}
}

func absResiduals(actual, pred []float64) []float64 {
	m := min(len(actual), len(pred))
	out := make([]float64, m)
	for i := 0; i < m; i++ {
		out[i] = math.Abs(actual[i] - pred[i])
	}
	return out
}

func quantile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64{}, values...)
	sort.Float64s(cp)
	if q <= 0 {
		return cp[0]
	}
	if q >= 1 {
		return cp[len(cp)-1]
	}
	pos := q * float64(len(cp)-1)
	i := int(math.Floor(pos))
	j := int(math.Ceil(pos))
	if i == j {
		return cp[i]
	}
	w := pos - float64(i)
	return cp[i]*(1-w) + cp[j]*w
}

func meanWidth(lo, hi []float64) float64 {
	if len(lo) == 0 {
		return 0
	}
	s := 0.0
	for i := range lo {
		s += hi[i] - lo[i]
	}
	return s / float64(len(lo))
}

// CalibrateIntervals is the tool entry: wrap a point path with a chosen method.
func CalibrateIntervals(method string, point, calibActual, calibPred, holdout []float64, alpha float64) (IntervalForecast, error) {
	switch method {
	case "", "split", "split_conformal":
		out := SplitConformal(point, calibActual, calibPred, alpha)
		scoreHoldout(&out, holdout)
		return out, nil
	case "enbpi":
		out := EnbPI(point, calibActual, calibPred, alpha)
		scoreHoldout(&out, holdout)
		return out, nil
	case "aci":
		base := SplitConformal(point, calibActual, calibPred, alpha)
		out := AdaptiveConformal(point, holdout, base.Lo, base.Hi, alpha, 0.05)
		return out, nil
	case "gaussian":
		out := GaussianInterval(point, calibActual, alpha)
		scoreHoldout(&out, holdout)
		return out, nil
	default:
		return IntervalForecast{}, fmt.Errorf("unknown interval method %s", method)
	}
}

func scoreHoldout(out *IntervalForecast, holdout []float64) {
	if len(holdout) == 0 {
		return
	}
	out.Coverage = Coverage(holdout, out.Lo, out.Hi)
	out.Width = meanWidth(out.Lo, out.Hi)
	out.Winkler = Winkler(holdout, out.Lo, out.Hi, out.Alpha)
}
