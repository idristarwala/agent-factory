package timeseries

import "math"

// ChangePoint is one detected regime boundary. Index is the first point of the new regime.
type ChangePoint struct {
	Index  int     `json:"index"`
	Score  float64 `json:"score"`
	Kind   string  `json:"kind"`
	Method string  `json:"method"`
}

// PELT finds multiple offline change points with L2 segment cost and pruning.
// Forecasting regime detection should call this rather than duplicating it.
func PELT(values []float64, penalty float64, minSize int) []ChangePoint {
	n := len(values)
	if n < 8 {
		return nil
	}
	if minSize < 2 {
		minSize = 2
	}
	if penalty <= 0 {
		v := Variance(values)
		if v == 0 {
			v = 1
		}
		penalty = math.Max(1, 2*math.Log(float64(n))*v)
	}
	prefix := make([]float64, n+1)
	prefixSq := make([]float64, n+1)
	for i, v := range values {
		prefix[i+1] = prefix[i] + v
		prefixSq[i+1] = prefixSq[i] + v*v
	}
	cost := func(start, end int) float64 {
		length := float64(end - start)
		if length <= 0 {
			return 0
		}
		sum := prefix[end] - prefix[start]
		sq := prefixSq[end] - prefixSq[start]
		c := sq - (sum*sum)/length
		if c < 0 {
			return 0
		}
		return c
	}
	F := make([]float64, n+1)
	prev := make([]int, n+1)
	for i := range F {
		F[i] = math.Inf(1)
		prev[i] = -1
	}
	F[0] = -penalty
	candidates := []int{0}
	for t := minSize; t <= n; t++ {
		best := math.Inf(1)
		bestS := 0
		next := make([]int, 0, len(candidates)+1)
		for _, s := range candidates {
			if t-s < minSize {
				next = append(next, s)
				continue
			}
			val := F[s] + cost(s, t) + penalty
			if val < best {
				best = val
				bestS = s
			}
			if F[s]+cost(s, t) <= best {
				next = append(next, s)
			}
		}
		F[t] = best
		prev[t] = bestS
		next = append(next, t)
		candidates = uniqueInts(next)
	}
	var idx []int
	for t := n; t > 0; {
		s := prev[t]
		if s <= 0 {
			break
		}
		idx = append(idx, s)
		t = s
	}
	for i, j := 0, len(idx)-1; i < j; i, j = i+1, j-1 {
		idx[i], idx[j] = idx[j], idx[i]
	}
	out := make([]ChangePoint, 0, len(idx))
	for _, i := range idx {
		left := Mean(values[max(0, i-minSize):i])
		rightEnd := i + minSize
		if rightEnd > n {
			rightEnd = n
		}
		right := Mean(values[i:rightEnd])
		out = append(out, ChangePoint{Index: i, Score: round6(math.Abs(right - left)), Kind: "mean_shift", Method: "pelt"})
	}
	return out
}

// BOCPD is an online Bayesian change-point detector using a Gaussian run-length posterior.
func BOCPD(values []float64, hazard float64, threshold float64) []ChangePoint {
	n := len(values)
	if n < 8 {
		return nil
	}
	if hazard <= 0 || hazard >= 1 {
		hazard = 1.0 / 80.0
	}
	if threshold <= 0 {
		threshold = 0.2
	}
	prefix := n / 5
	if prefix < 8 {
		prefix = 8
	}
	if prefix > n {
		prefix = n
	}
	scaled, variance := scaleWithPrefix(values, prefix)
	R := make([][]float64, n+1)
	R[0] = []float64{1}
	mean := []float64{0}
	count := []float64{1}
	var out []ChangePoint
	last := -minSizeGuard(n)
	prevMAP := 0
	for t := 1; t <= n; t++ {
		x := scaled[t-1]
		pred := make([]float64, t)
		growth := make([]float64, t+1)
		cpMass := 0.0
		for r := 0; r < t; r++ {
			mu := 0.0
			if r < len(mean) {
				mu = mean[r]
			}
			pred[r] = gaussianPDF(x, mu, variance)
			mass := 0.0
			if r < len(R[t-1]) {
				mass = R[t-1][r]
			}
			growth[r+1] = mass * pred[r] * (1 - hazard)
			cpMass += mass * pred[r] * hazard
		}
		growth[0] = cpMass
		norm := 0.0
		for _, v := range growth {
			norm += v
		}
		if norm == 0 {
			norm = 1
		}
		R[t] = make([]float64, t+1)
		mapR, mapP := 0, -1.0
		for r := 0; r <= t; r++ {
			R[t][r] = growth[r] / norm
			if R[t][r] > mapP {
				mapP = R[t][r]
				mapR = r
			}
		}
		newMean := make([]float64, t+1)
		newCount := make([]float64, t+1)
		newMean[0] = x
		newCount[0] = 1
		for r := 1; r <= t; r++ {
			prevC := 1.0
			prevM := 0.0
			if r-1 < len(count) {
				prevC = count[r-1]
				prevM = mean[r-1]
			}
			c := prevC + 1
			newCount[r] = c
			newMean[r] = prevM + (x-prevM)/c
		}
		mean, count = newMean, newCount
		reset := R[t][0] >= threshold || (prevMAP >= 6 && mapR <= 2)
		if t >= 6 && reset && t-1-last >= 5 {
			score := R[t][0]
			if mapR <= 2 && prevMAP >= 6 {
				score = math.Max(score, 1-float64(mapR)/float64(prevMAP+1))
			}
			out = append(out, ChangePoint{Index: t - 1, Score: round6(score), Kind: "run_length_reset", Method: "bocpd"})
			last = t - 1
		}
		prevMAP = mapR
	}
	return out
}

func robustScale(values []float64) []float64 {
	scaled, _ := scaleWithPrefix(values, len(values))
	return scaled
}

func scaleWithPrefix(values []float64, prefix int) ([]float64, float64) {
	if prefix <= 0 || prefix > len(values) {
		prefix = len(values)
	}
	base := values[:prefix]
	med := Median(base)
	mad := MAD(base)
	scale := madScale * mad
	if scale == 0 {
		sd := math.Sqrt(Variance(base))
		if sd == 0 {
			sd = 1
		}
		scale = sd
	}
	out := make([]float64, len(values))
	for i, v := range values {
		out[i] = (v - med) / scale
	}
	return out, 1
}

// DetectChangepoints runs PELT, BOCPD, or both and merges nearby hits.
func DetectChangepoints(values []float64, method string, penalty float64) []ChangePoint {
	switch method {
	case "bocpd":
		return BOCPD(values, 0, 0)
	case "pelt":
		return PELT(values, penalty, 4)
	default:
		pelt := PELT(values, penalty, 4)
		bocpd := BOCPD(values, 0, 0)
		return mergeChangepoints(pelt, bocpd, 3)
	}
}

func mergeChangepoints(a, b []ChangePoint, tol int) []ChangePoint {
	all := append(append([]ChangePoint{}, a...), b...)
	if len(all) == 0 {
		return nil
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].Index < all[i].Index {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	out := []ChangePoint{all[0]}
	for _, cp := range all[1:] {
		last := &out[len(out)-1]
		if absInt(cp.Index-last.Index) <= tol {
			if cp.Score > last.Score {
				*last = cp
			}
			continue
		}
		out = append(out, cp)
	}
	return out
}

func gaussianPDF(x, mu, variance float64) float64 {
	if variance <= 0 {
		variance = 1
	}
	z := (x - mu) / math.Sqrt(variance)
	return math.Exp(-0.5*z*z) / math.Sqrt(2*math.Pi*variance)
}

func uniqueInts(in []int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func minSizeGuard(n int) int {
	if n < 8 {
		return n
	}
	return 8
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
