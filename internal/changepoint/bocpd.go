package changepoint

import "math"

// BOCPDOptions configures Bayesian online change-point detection.
type BOCPDOptions struct {
	Hazard     float64 // P(change) per step; default 1/100
	Mu0        float64
	Kappa0     float64
	Alpha0     float64
	Beta0      float64
	Threshold  float64 // posterior mass on run length 0
	MaxRunKeep int
}

// BOCPDResult is the online run-length MAP path and detected changes.
type BOCPDResult struct {
	ChangePoints []int     `json:"change_points"`
	RunLength    []int     `json:"run_length"`
	PChange      []float64 `json:"p_change"`
	N            int       `json:"n"`
}

// BOCPD runs Adams-MacKay Gaussian BOCPD with a constant hazard.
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

	// Joint P(r_t, x_1:t) over run lengths.
	joint := []float64{1}
	mu := []float64{mu0}
	kappa := []float64{kappa0}
	alpha := []float64{alpha0}
	beta := []float64{beta0}

	runMAP := make([]int, n)
	pChange := make([]float64, n)
	var cps []int

	for t, x := range values {
		pred := make([]float64, len(joint))
		for r := range joint {
			pred[r] = studentPDF(x, mu[r], beta[r]*(kappa[r]+1)/(alpha[r]*kappa[r]), 2*alpha[r])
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
			growth = growth[:maxKeep]
			newMu = newMu[:maxKeep]
			newKappa = newKappa[:maxKeep]
			newAlpha = newAlpha[:maxKeep]
			newBeta = newBeta[:maxKeep]
			// renormalize
			s := 0.0
			for _, v := range growth {
				s += v
			}
			if s > 0 {
				for i := range growth {
					growth[i] /= s
				}
			}
		}

		bestR, bestP := 0, -1.0
		for r, p := range growth {
			if p > bestP {
				bestP = p
				bestR = r
			}
		}
		runMAP[t] = bestR
		pChange[t] = growth[0]
		if t > 0 && growth[0] >= thresh && bestR <= 2 {
			if len(cps) == 0 || t-cps[len(cps)-1] >= 3 {
				cps = append(cps, t)
			}
		}
		joint, mu, kappa, alpha, beta = growth, newMu, newKappa, newAlpha, newBeta
	}
	return BOCPDResult{ChangePoints: cps, RunLength: runMAP, PChange: pChange, N: n}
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
