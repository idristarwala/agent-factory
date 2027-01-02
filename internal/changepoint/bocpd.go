package changepoint

import (
	"math"
	"sort"
)

const (
	// bocpdRecent is how many points back a run may have started and still
	// count as a recent change.
	bocpdRecent = 10
	// bocpdConfirm is how many points each side of a change needs before it is
	// reported, so one odd value is not enough.
	bocpdConfirm = 3
	// bocpdMinShift is how many standard errors the level must move.
	bocpdMinShift = 4.5
	// bocpdWarmup is how many points the first noise estimate needs. Nothing is
	// reported before it.
	bocpdWarmup = 16
	// bocpdNoiseWindow is how many recent points the noise estimate uses.
	bocpdNoiseWindow = 256
)

// BOCPDOptions configures Bayesian online change-point detection. When Mu0 and
// Beta0 are both unset, a new run starts from the median and noise level of the
// points just before it, so the answer does not depend on the unit of measure.
// Set them to give the prior in the units of the series.
type BOCPDOptions struct {
	Hazard     float64 // P(change) per step; default 1/100
	Mu0        float64
	Kappa0     float64
	Alpha0     float64
	Beta0      float64
	Threshold  float64 // PChange needed to report a change; default 0.5
	MaxRunKeep int
}

// BOCPDResult is the online run-length MAP path and detected changes.
// ChangePoints are the first index of each new regime, and Scores holds the
// PChange that confirmed each one. PChange[t] is the probability at t that a
// new regime started within the last ten points. It leaves out run length 0,
// whose mass always equals the hazard. A change is reported only when the level
// also moved, because a single spike resets the run length without starting a
// new regime. RunLength stops growing at MaxRunKeep-1.
//
// Results at t use values up to t only, so later points never change them.
// PChange is 0 and nothing is reported for the first bocpdWarmup-1 points.
type BOCPDResult struct {
	ChangePoints []int     `json:"change_points"`
	Scores       []float64 `json:"scores"`
	RunLength    []int     `json:"run_length"`
	PChange      []float64 `json:"p_change"`
	N            int       `json:"n"`
}

// BOCPD runs Adams-MacKay Gaussian BOCPD with a constant hazard. Values must be
// finite; the tools that call it refuse other numbers.
func BOCPD(values []float64, opt BOCPDOptions) BOCPDResult {
	n := len(values)
	hazard := opt.Hazard
	if hazard <= 0 || hazard >= 1 {
		hazard = 0.01
	}
	mu0 := opt.Mu0
	kappa0 := opt.Kappa0
	if kappa0 <= 0 {
		kappa0 = 1
	}
	alpha0 := opt.Alpha0
	if alpha0 <= 0 {
		alpha0 = 1
	}
	beta0 := opt.Beta0
	if beta0 <= 0 {
		beta0 = 1
	}
	thresh := opt.Threshold
	if thresh <= 0 {
		thresh = 0.5
	}
	maxKeep := opt.MaxRunKeep
	if maxKeep <= 0 {
		maxKeep = 256
	}
	if maxKeep < bocpdRecent+2 {
		maxKeep = bocpdRecent + 2
	}
	ownPrior := opt.Mu0 == 0 && opt.Beta0 <= 0
	// The warm-up points share one estimate. After them it only looks back.
	center, noise, rho := noiseLevel(values[:min(n, bocpdWarmup)])
	if ownPrior {
		mu0, beta0 = center, noise*noise
	}

	// Joint P(r_t, x_1:t) over run lengths.
	joint := []float64{1}
	mu := []float64{mu0}
	kappa := []float64{kappa0}
	alpha := []float64{alpha0}
	beta := []float64{beta0}

	runMAP := make([]int, n)
	pChange := make([]float64, n)
	var cps []int
	var scores []float64

	for t, x := range values {
		pred := make([]float64, len(joint))
		for r := range joint {
			// In noise units, so that the density floor means the same in any unit.
			pred[r] = studentPDF((x-mu[r])/noise, 0, beta[r]*(kappa[r]+1)/(alpha[r]*kappa[r])/(noise*noise), 2*alpha[r])
		}
		growth := make([]float64, len(joint)+1)
		cpMass := 0.0
		for r := range joint {
			growth[r+1] = joint[r] * pred[r] * (1 - hazard)
			cpMass += joint[r] * pred[r] * hazard
		}
		growth[0] = cpMass
		norm := 0.0
		for _, v := range growth {
			norm += v
		}
		if norm <= 0 || math.IsNaN(norm) {
			norm = 1
		}
		for i := range growth {
			growth[i] /= norm
		}

		if t >= bocpdWarmup {
			center, noise, rho = noiseLevel(values[max(0, t+1-bocpdNoiseWindow) : t+1])
			if ownPrior {
				mu0, beta0 = center, noise*noise
			}
		}

		// Predictive parameter update.
		newMu := make([]float64, len(growth))
		newKappa := make([]float64, len(growth))
		newAlpha := make([]float64, len(growth))
		newBeta := make([]float64, len(growth))
		newMu[0], newKappa[0], newAlpha[0], newBeta[0] = mu0, kappa0, alpha0, beta0
		for r := range joint {
			k := kappa[r]
			m := mu[r]
			newMu[r+1] = (k*m + x) / (k + 1)
			newKappa[r+1] = k + 1
			newAlpha[r+1] = alpha[r] + 0.5
			newBeta[r+1] = beta[r] + (k*(x-m)*(x-m))/(2*(k+1))
		}

		if len(growth) > maxKeep {
			// Fold the longest run into the one before it. Dropping it would
			// throw away the "nothing changed" mass on a long quiet series.
			last := maxKeep - 1
			if growth[maxKeep] > growth[last] {
				newMu[last], newKappa[last] = newMu[maxKeep], newKappa[maxKeep]
				newAlpha[last], newBeta[last] = newAlpha[maxKeep], newBeta[maxKeep]
			}
			growth[last] += growth[maxKeep]
			growth = growth[:maxKeep]
			newMu, newKappa = newMu[:maxKeep], newKappa[:maxKeep]
			newAlpha, newBeta = newAlpha[:maxKeep], newBeta[:maxKeep]
		}

		bestR, bestP := 0, -1.0
		for r, p := range growth {
			if p > bestP {
				bestP = p
				bestR = r
			}
		}
		runMAP[t] = bestR
		// A run of length r covers the last r points. Runs of length t+1 started
		// with the series itself, so they are not a change.
		for r := 1; t >= bocpdWarmup-1 && r <= bocpdRecent && r <= t && r < len(growth); r++ {
			pChange[t] += growth[r]
		}
		if pChange[t] >= thresh && bestR >= bocpdConfirm && bestR <= bocpdRecent {
			start, before := t-bestR+1, 0
			if len(cps) > 0 {
				before = cps[len(cps)-1]
			}
			if start-before >= bocpdConfirm && levelShift(values[before:start], values[start:t+1], noise, rho) >= bocpdMinShift {
				cps = append(cps, start)
				scores = append(scores, pChange[t])
			}
		}
		joint, mu, kappa, alpha, beta = growth, newMu, newKappa, newAlpha, newBeta
	}
	return BOCPDResult{ChangePoints: cps, Scores: scores, RunLength: runMAP, PChange: pChange, N: n}
}

// noiseLevel returns the median of a series, its noise level, and the
// correlation between neighbors. The last two come from clipped point-to-point
// changes, so level shifts and spikes barely affect them.
func noiseLevel(values []float64) (center, noise, rho float64) {
	if len(values) < 2 {
		return 0, 1, 0
	}
	center = median(values)
	diffs := make([]float64, len(values)-1)
	sizes := make([]float64, len(diffs))
	for i := range diffs {
		diffs[i] = values[i+1] - values[i]
		sizes[i] = math.Abs(diffs[i])
	}
	step := 1.4826 * median(sizes)
	floor := 1e-9 * math.Abs(center)
	if step > floor {
		// Neighboring changes of a series with lag-one correlation rho
		// correlate at -(1-rho)/2, and their variance is 2(1-rho) times its own.
		var cross, square float64
		for i := range diffs {
			diffs[i] = math.Max(-3*step, math.Min(3*step, diffs[i]))
			square += diffs[i] * diffs[i]
			if i > 0 {
				cross += diffs[i] * diffs[i-1]
			}
		}
		rho = math.Max(0, math.Min(0.95, 1+2*cross/square))
		noise = step / math.Sqrt(2*(1-rho))
		// A short stretch can look less correlated than it is, so add one
		// standard error.
		rho = math.Min(0.95, rho+1/math.Sqrt(float64(len(diffs))))
	} else {
		// Most neighbors are equal.
		noise = math.Sqrt(variance(values))
	}
	if noise <= floor {
		// A constant series. Any visible step is far outside this.
		noise = math.Max(1e-3*math.Abs(center), 1e-9)
	}
	return center, noise, rho
}

// levelShift returns how many standard errors apart two stretches are. It
// compares medians, and widens the error when neighbors are correlated.
func levelShift(before, after []float64, noise, rho float64) float64 {
	se := noise * math.Sqrt((1+rho)/(1-rho)*(1/float64(len(before))+1/float64(len(after))))
	return math.Abs(median(after)-median(before)) / se
}

func median(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func studentPDF(x, mu, scale, nu float64) float64 {
	if scale <= 0 {
		scale = 1e-12
	}
	if nu <= 0 {
		nu = 1
	}
	z := (x - mu) / math.Sqrt(scale)
	// Unnormalized Student-t kernel is enough after later normalization of the
	// joint, but a proper density keeps hazard mixing calibrated.
	logC := lgamma((nu+1)/2) - lgamma(nu/2) - 0.5*math.Log(nu*math.Pi*scale)
	logP := logC - ((nu+1)/2)*math.Log(1+z*z/nu)
	p := math.Exp(logP)
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return 1e-12
	}
	return math.Max(p, 1e-12)
}

func lgamma(x float64) float64 {
	v, _ := math.Lgamma(x)
	return v
}
