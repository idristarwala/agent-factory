package timeseries

import "math"

// SubsequenceResult holds Matrix Profile and Sub-PCA scores.
type SubsequenceResult struct {
	Window        int       `json:"window"`
	MatrixProfile []float64 `json:"matrix_profile"`
	SubPCA        []float64 `json:"sub_pca"`
	Scores        []float64 `json:"scores"`
	Discords      []int     `json:"discords"`
	Method        string    `json:"method"`
	N             int       `json:"n"`
}

// ScoreSubsequences computes Matrix Profile discord scores and Sub-PCA reconstruction error.
func ScoreSubsequences(values []float64, window int) SubsequenceResult {
	n := len(values)
	if window < 4 {
		window = 8
	}
	if n > 0 && window > n/2 {
		window = max(4, n/4)
	}
	mp := matrixProfile(values, window)
	pca := subPCA(values, window, 2)
	scores := make([]float64, n)
	pointMP := profileToPoints(mp, window, n)
	pointPCA := profileToPoints(pca, window, n)
	medMP, madMP := Median(pointMP), MAD(pointMP)
	medPCA, madPCA := Median(pointPCA), MAD(pointPCA)
	// Only a stretch unlike the others is a discord. A low distance means the
	// stretch repeats, so it scores 0. Differences at rounding size do too.
	size := math.Sqrt(float64(window))
	tolMP, tolPCA := 1e-6*size, 1e-6*size*math.Sqrt(Variance(values))
	for i := 0; i < n; i++ {
		scores[i] = round6(math.Max(upperRobustZ(pointMP[i], medMP, madMP, tolMP), upperRobustZ(pointPCA[i], medPCA, madPCA, tolPCA)))
	}
	discords := topKIndices(scores, 5)
	return SubsequenceResult{
		Window: window, MatrixProfile: roundSlice(pointMP), SubPCA: roundSlice(pointPCA),
		Scores: scores, Discords: discords, Method: "matrix_profile_sub_pca", N: n,
	}
}

func matrixProfile(values []float64, window int) []float64 {
	n := len(values)
	m := n - window + 1
	if m <= 1 {
		return make([]float64, max(m, 0))
	}
	profile := make([]float64, m)
	for i := 0; i < m; i++ {
		profile[i] = math.Inf(1)
	}
	excl := window / 2
	if excl < 1 {
		excl = 1
	}
	for i := 0; i < m; i++ {
		for j := i + excl; j < m; j++ {
			d := znormDist(values[i:i+window], values[j:j+window])
			if d < profile[i] {
				profile[i] = d
			}
			if d < profile[j] {
				profile[j] = d
			}
		}
	}
	for i := range profile {
		if math.IsInf(profile[i], 1) {
			profile[i] = 0
		}
	}
	return profile
}

func subPCA(values []float64, window, components int) []float64 {
	n := len(values)
	m := n - window + 1
	if m <= 1 {
		return make([]float64, max(m, 0))
	}
	if components < 1 {
		components = 1
	}
	if components > window {
		components = window
	}
	// Covariance of lag-embedded windows, then reconstruction error of the first PCs.
	mean := make([]float64, window)
	for i := 0; i < m; i++ {
		for j := 0; j < window; j++ {
			mean[j] += values[i+j]
		}
	}
	for j := range mean {
		mean[j] /= float64(m)
	}
	cov := make([][]float64, window)
	for i := range cov {
		cov[i] = make([]float64, window)
	}
	for r := 0; r < m; r++ {
		for i := 0; i < window; i++ {
			di := values[r+i] - mean[i]
			for j := i; j < window; j++ {
				cov[i][j] += di * (values[r+j] - mean[j])
			}
		}
	}
	for i := 0; i < window; i++ {
		for j := i; j < window; j++ {
			cov[i][j] /= float64(m)
			cov[j][i] = cov[i][j]
		}
	}
	pcs := powerPCs(cov, components)
	err := make([]float64, m)
	for r := 0; r < m; r++ {
		centered := make([]float64, window)
		for j := 0; j < window; j++ {
			centered[j] = values[r+j] - mean[j]
		}
		recon := make([]float64, window)
		for _, pc := range pcs {
			dot := 0.0
			for j := 0; j < window; j++ {
				dot += centered[j] * pc[j]
			}
			for j := 0; j < window; j++ {
				recon[j] += dot * pc[j]
			}
		}
		ss := 0.0
		for j := 0; j < window; j++ {
			d := centered[j] - recon[j]
			ss += d * d
		}
		err[r] = math.Sqrt(ss)
	}
	return err
}

func powerPCs(cov [][]float64, k int) [][]float64 {
	n := len(cov)
	pcs := make([][]float64, 0, k)
	work := cloneMatrix(cov)
	for c := 0; c < k; c++ {
		v := make([]float64, n)
		v[c%n] = 1
		for iter := 0; iter < 24; iter++ {
			next := matVec(work, v)
			norm := vecNorm(next)
			if norm == 0 {
				break
			}
			for i := range next {
				next[i] /= norm
			}
			v = next
		}
		pcs = append(pcs, v)
		// Deflate
		lambda := 0.0
		Av := matVec(work, v)
		for i := range v {
			lambda += v[i] * Av[i]
		}
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				work[i][j] -= lambda * v[i] * v[j]
			}
		}
	}
	return pcs
}

func znormDist(a, b []float64) float64 {
	ma, mb := Mean(a), Mean(b)
	sa, sb := math.Sqrt(Variance(a)), math.Sqrt(Variance(b))
	if sa == 0 {
		sa = 1
	}
	if sb == 0 {
		sb = 1
	}
	sum := 0.0
	for i := range a {
		d := (a[i]-ma)/sa - (b[i]-mb)/sb
		sum += d * d
	}
	return math.Sqrt(sum)
}

func profileToPoints(profile []float64, window, n int) []float64 {
	out := make([]float64, n)
	counts := make([]int, n)
	for i, v := range profile {
		for j := 0; j < window && i+j < n; j++ {
			out[i+j] += v
			counts[i+j]++
		}
	}
	for i := range out {
		if counts[i] > 0 {
			out[i] /= float64(counts[i])
		}
	}
	return out
}

func topKIndices(scores []float64, k int) []int {
	type pair struct {
		i int
		s float64
	}
	all := make([]pair, len(scores))
	for i, s := range scores {
		all[i] = pair{i: i, s: s}
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].s > all[i].s {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	if k > len(all) {
		k = len(all)
	}
	out := make([]int, 0, k)
	for i := 0; i < k; i++ {
		if all[i].s <= 0 {
			break
		}
		out = append(out, all[i].i)
	}
	return out
}

func roundSlice(values []float64) []float64 {
	out := make([]float64, len(values))
	for i, v := range values {
		out[i] = round6(v)
	}
	return out
}

func cloneMatrix(m [][]float64) [][]float64 {
	out := make([][]float64, len(m))
	for i := range m {
		out[i] = append([]float64{}, m[i]...)
	}
	return out
}

func matVec(m [][]float64, v []float64) []float64 {
	out := make([]float64, len(v))
	for i := range m {
		sum := 0.0
		for j := range v {
			sum += m[i][j] * v[j]
		}
		out[i] = sum
	}
	return out
}

func vecNorm(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x * x
	}
	return math.Sqrt(sum)
}
