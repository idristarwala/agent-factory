package causal

import (
	"math"
	"math/rand"
	"slices"
	"sort"

	"github.com/idristarwala/agent-factory/internal/learning"
)

// placeboResamples is how many shuffled treatments one effect is compared with.
const placeboResamples = 199

// minFreeRows is how many rows must remain, beyond the fitted coefficients, to
// hold every lag of every series constant.
const minFreeRows = 20

// lagTest is the partial correlation of one lagged source with a target.
type lagTest struct {
	source, target, lag int
	corr, p, adjusted   float64
}

// lagTests regresses each target on the past of every series and tests each
// source and lag in that regression. The target's own past is always included,
// so a series that only follows itself does not look caused by another one.
//
// All lags of all series are held constant when the rows allow it. A short
// series holds constant the past of the target and the source, and the other
// series at the tested lag.
func lagTests(columns [][]float64, maxLag int) []lagTest {
	v, rows := len(columns), len(columns[0])-maxLag
	past := make([][]float64, 0, v*maxLag) // column of series s at lag l is s*maxLag+l-1
	now := make([][]float64, v)
	for s, values := range columns {
		now[s] = unit(values[maxLag:])
		for lag := 1; lag <= maxLag; lag++ {
			past = append(past, unit(values[maxLag-lag:len(values)-lag]))
		}
	}
	gram := make([][]float64, len(past))
	for i := range past {
		gram[i] = make([]float64, len(past))
		for j := 0; j <= i; j++ {
			gram[i][j] = dot(past[i], past[j])
			gram[j][i] = gram[i][j]
		}
	}
	out := make([]lagTest, 0, v*(v-1)*maxLag)
	all := make([]int, len(past))
	for i := range all {
		all[i] = i
	}
	full := rows-1-len(all) >= minFreeRows
	var factor [][]float64
	units := make([][]float64, len(past))
	if full {
		factor = factorGram(gram, all)
		for i := range units {
			units[i] = forwardUnit(factor, i)
		}
	}
	for t := range columns {
		withNow := make([]float64, len(past))
		for i := range past {
			withNow[i] = dot(past[i], now[t])
		}
		nowNow := dot(now[t], now[t])
		var solvedNow []float64
		if full {
			solvedNow = forwardSolve(factor, withNow)
		}
		for s := range columns {
			if s == t {
				continue
			}
			for lag := 1; lag <= maxLag; lag++ {
				source, target, held := units[s*maxLag+lag-1], solvedNow, len(all)
				if !full {
					var used []int
					var usedNow []float64
					for other := range columns {
						for l := 1; l <= maxLag; l++ {
							if other == t || other == s || l == lag {
								used = append(used, other*maxLag+l-1)
								usedNow = append(usedNow, withNow[other*maxLag+l-1])
							}
						}
					}
					short := factorGram(gram, used)
					source = forwardUnit(short, slices.Index(used, s*maxLag+lag-1))
					target, held = forwardSolve(short, usedNow), len(used)
				}
				corr, p := partialCorr(source, target, nowNow, rows-1-held)
				out = append(out, lagTest{source: s, target: t, lag: lag, corr: corr, p: p})
			}
		}
	}
	// The tests share series, so a correction that assumes independent tests is
	// not enough.
	raw := make([]float64, len(out))
	for i := range out {
		raw[i] = out[i].p
	}
	for i, adjusted := range learning.AdjustPValues(raw, "benjamini_yekutieli") {
		out[i].adjusted = adjusted
	}
	return out
}

// partialCorr is the correlation left between one used column and the target
// once the other used columns are held constant, with its Student-t p-value.
// source and target are that column and the target solved against the factor.
func partialCorr(source, target []float64, nowNow float64, dof int) (float64, float64) {
	own := 1 / dot(source, source) // the share of the column the others do not explain
	if dof < 1 || own <= 1e-10 {
		return 0, 1
	}
	beta := dot(source, target)
	residual := math.Max(nowNow-dot(target, target), 0)
	without := residual + beta*beta*own
	if without <= 1e-10*nowNow || nowNow == 0 {
		return 0, 1
	}
	corr := math.Max(-1, math.Min(1, beta*math.Sqrt(own/without)))
	if 1-corr*corr < 1e-12 {
		return corr, 0
	}
	return corr, learning.StudentTTwoSided(corr*math.Sqrt(float64(dof)/(1-corr*corr)), float64(dof))
}

// factorGram returns the lower triangle L with L times its transpose equal to
// the products of the used columns. The columns have length one, and the tiny
// addition keeps repeated columns from failing: they end up with nothing of
// their own.
func factorGram(gram [][]float64, used []int) [][]float64 {
	l := make([][]float64, len(used))
	for i, a := range used {
		l[i] = make([]float64, i+1)
		for j := range i {
			l[i][j] = (gram[a][used[j]] - dot(l[i][:j], l[j][:j])) / l[j][j]
		}
		l[i][i] = math.Sqrt(math.Max(gram[a][a]+1e-11-dot(l[i][:i], l[i][:i]), 1e-12))
	}
	return l
}

// forwardSolve returns x with L times x equal to b. For two such solutions x
// and y, x times y is b times the inverse of the products times the other
// right-hand side, so the inverse itself is never needed.
func forwardSolve(l [][]float64, b []float64) []float64 {
	x := make([]float64, len(b))
	for i := range b {
		x[i] = (b[i] - dot(l[i][:i], x[:i])) / l[i][i]
	}
	return x
}

// forwardUnit solves for the right-hand side that is one at a position and zero
// elsewhere.
func forwardUnit(l [][]float64, at int) []float64 {
	b := make([]float64, len(l))
	b[at] = 1
	return forwardSolve(l, b)
}

// unit centers a column and scales it to length one. A constant column is zero.
func unit(values []float64) []float64 {
	out := centered(values)
	size := math.Sqrt(dot(out, out))
	for i := range out {
		if size <= 1e-12*math.Abs(values[i]) || size == 0 {
			clear(out)
			break
		}
		out[i] /= size
	}
	return out
}

// effectPValue tests the coefficient of x in y = a + b*x + controls. rx and
// resid are x and y after everything else is fitted, and params counts the
// fitted coefficients. The standard error is Newey-West, because neighboring
// rows of a series are rarely independent. The wide bandwidth and the matching
// degrees of freedom follow Lazarus, Lewis, Stock and Watson (2018).
func effectPValue(estimate float64, rx, resid []float64, params int) float64 {
	n := len(rx)
	if n <= params {
		return 1
	}
	ssx, sse := dot(rx, rx), dot(resid, resid)
	if ssx == 0 {
		return 1
	}
	if sse <= 1e-20*estimate*estimate*ssx {
		return 0
	}
	bandwidth := hacBandwidth(n)
	score := make([]float64, n)
	for i := range score {
		score[i] = rx[i] * resid[i]
	}
	long := dot(score, score)
	for lag := 1; lag <= bandwidth; lag++ {
		long += 2 * (1 - float64(lag)/float64(bandwidth+1)) * dot(score[lag:], score[:n-lag])
	}
	se := math.Sqrt(long*float64(n)/float64(n-params)) / ssx
	if se == 0 {
		return 1
	}
	dof := math.Min(float64(n-params), 1.5*float64(n)/float64(bandwidth+1))
	return learning.StudentTTwoSided(estimate/se, dof)
}

func hacBandwidth(n int) int {
	return max(0, min(n-1, int(math.Ceil(1.3*math.Sqrt(float64(n))))-1))
}

// placeboTest compares the effect with the effects of shuffled treatments. It
// moves whole blocks, so a shuffled treatment keeps the short-term pattern of
// the real one. rx and ry have the controls removed. It returns the 95th
// percentile of the placebo effects and the share at least as large as the real
// one.
func placeboTest(rx, ry []float64) (float64, float64) {
	n, ssx := len(rx), dot(rx, rx)
	if ssx == 0 {
		return 0, 1
	}
	observed := math.Abs(dot(rx, ry))
	block := int(math.Ceil(math.Sqrt(float64(n))))
	rng := rand.New(rand.NewSource(17)) // fixed, so a result can be repeated
	effects := make([]float64, placeboResamples)
	atLeast := 1
	shuffled := make([]float64, 0, n)
	for k := range effects {
		shuffled = shuffled[:0]
		offset := rng.Intn(n)
		for _, b := range rng.Perm((n + block - 1) / block) {
			for i := b * block; i < min((b+1)*block, n); i++ {
				shuffled = append(shuffled, rx[(offset+i)%n])
			}
		}
		got := math.Abs(dot(shuffled, ry))
		if got >= observed*(1-1e-9) {
			atLeast++
		}
		effects[k] = got / ssx
	}
	sort.Float64s(effects)
	return effects[placeboResamples*95/100], float64(atLeast) / float64(placeboResamples+1)
}
