// Package causal discovers lagged directed graphs and estimates refuted effects.
package causal

import (
	"fmt"
	"math"
	"sort"
)

const (
	DefaultMaxLag = 3
	DefaultAlpha  = 0.05
	hardMaxRows   = 20000
	hardMaxVars   = 24
)

// Edge is one directed lagged relationship.
type Edge struct {
	Source string  `json:"source"`
	Target string  `json:"target"`
	Lag    int     `json:"lag"`
	Corr   float64 `json:"corr"`
	PValue float64 `json:"p_value"`
}

// Graph is a discovered causal graph.
type Graph struct {
	Edges  []Edge   `json:"edges"`
	Nodes  []string `json:"nodes"`
	MaxLag int      `json:"max_lag"`
	Alpha  float64  `json:"alpha"`
	N      int      `json:"n"`
	Method string   `json:"method"`
}

// Effect is a DoWhy-style estimate with refutations.
type Effect struct {
	Treatment   string       `json:"treatment"`
	Outcome     string       `json:"outcome"`
	Estimate    float64      `json:"estimate"`
	PValue      float64      `json:"p_value"`
	N           int          `json:"n"`
	Refutations []Refutation `json:"refutations"`
	Survived    bool         `json:"survived"`
	Controls    []string     `json:"controls"`
}

// Refutation is one robustness check.
type Refutation struct {
	Kind     string  `json:"kind"`
	Estimate float64 `json:"estimate"`
	Passed   bool    `json:"passed"`
	Detail   string  `json:"detail"`
}

// DiscoverGraph runs a PCMCI-style lagged partial-correlation search.
func DiscoverGraph(series map[string][]float64, maxLag int, alpha float64) (Graph, error) {
	if maxLag <= 0 {
		maxLag = DefaultMaxLag
	}
	if alpha <= 0 {
		alpha = DefaultAlpha
	}
	nodes := make([]string, 0, len(series))
	n := -1
	for name, vals := range series {
		if name == "" {
			continue
		}
		if n < 0 {
			n = len(vals)
		}
		if len(vals) != n {
			return Graph{}, fmt.Errorf("series %s length %d != %d", name, len(vals), n)
		}
		nodes = append(nodes, name)
	}
	sort.Strings(nodes)
	if len(nodes) > hardMaxVars {
		nodes = nodes[:hardMaxVars]
	}
	if n > hardMaxRows {
		n = hardMaxRows
		for _, name := range nodes {
			series[name] = series[name][:n]
		}
	}
	if n < maxLag+8 {
		return Graph{Nodes: nodes, MaxLag: maxLag, Alpha: alpha, N: n, Method: "pcmci", Edges: []Edge{}}, nil
	}
	var edges []Edge
	for _, target := range nodes {
		for _, source := range nodes {
			if source == target {
				continue
			}
			for lag := 1; lag <= maxLag; lag++ {
				corr, p := partialLagged(series, source, target, lag, nodes)
				if p <= alpha && math.Abs(corr) >= 0.15 {
					edges = append(edges, Edge{Source: source, Target: target, Lag: lag, Corr: round6(corr), PValue: round6(p)})
				}
			}
		}
	}
	sort.SliceStable(edges, func(i, j int) bool {
		if edges[i].PValue != edges[j].PValue {
			return edges[i].PValue < edges[j].PValue
		}
		if edges[i].Source != edges[j].Source {
			return edges[i].Source < edges[j].Source
		}
		return edges[i].Target < edges[j].Target
	})
	return Graph{Edges: edges, Nodes: nodes, MaxLag: maxLag, Alpha: alpha, N: n, Method: "pcmci"}, nil
}

// EstimateEffect fits a linear backdoor model and runs placebo, random-cause, and subset refutations.
func EstimateEffect(series map[string][]float64, treatment, outcome string, controls []string) (Effect, error) {
	return EstimateEffectLag(series, treatment, outcome, controls, -1)
}

// EstimateEffectLag estimates the effect of treatment on outcome at the given lag.
// A negative lag selects the lag in 0..DefaultMaxLag with the strongest absolute correlation.
func EstimateEffectLag(series map[string][]float64, treatment, outcome string, controls []string, lag int) (Effect, error) {
	y := series[outcome]
	x := series[treatment]
	if len(y) == 0 || len(x) == 0 || len(y) != len(x) {
		return Effect{}, fmt.Errorf("treatment and outcome series are required and aligned")
	}
	if lag < 0 {
		lag = bestLag(x, y, DefaultMaxLag)
	}
	x, y, alignedControls := alignLag(x, y, controlMatrix(series, controls, len(y)), lag)
	est, p := olsEffect(y, x, alignedControls)
	out := Effect{Treatment: treatment, Outcome: outcome, Estimate: round6(est), PValue: round6(p), N: len(y), Controls: append([]string{}, controls...)}
	placeboX := shuffleCopy(x)
	placeboEst, _ := olsEffect(y, placeboX, alignedControls)
	placeboPass := math.Abs(placeboEst) < math.Max(0.05, 0.4*math.Abs(est))
	out.Refutations = append(out.Refutations, Refutation{Kind: "placebo_treatment", Estimate: round6(placeboEst), Passed: placeboPass, Detail: "shuffled treatment should collapse the effect"})
	randCtrl := randomCause(len(y))
	withRand := append(append([][]float64{}, alignedControls...), randCtrl)
	randEst, _ := olsEffect(y, x, withRand)
	randPass := math.Abs(randEst-est) <= math.Max(0.08, 0.35*math.Abs(est)+0.05)
	out.Refutations = append(out.Refutations, Refutation{Kind: "random_common_cause", Estimate: round6(randEst), Passed: randPass, Detail: "adding a random covariate should not move the effect"})
	half := len(y) * 4 / 5
	if half < 8 {
		half = len(y)
	}
	subEst, _ := olsEffect(y[:half], x[:half], trimControls(alignedControls, half))
	subPass := math.Abs(subEst-est) <= math.Max(0.1, 0.4*math.Abs(est)+0.05)
	out.Refutations = append(out.Refutations, Refutation{Kind: "data_subset", Estimate: round6(subEst), Passed: subPass, Detail: "an 80% subset should recover a similar effect"})
	out.Survived = placeboPass && randPass && subPass && p <= 0.1
	return out, nil
}

func bestLag(x, y []float64, maxLag int) int {
	best, bestAbs := 0, -1.0
	for lag := 0; lag <= maxLag; lag++ {
		if lag >= len(x) {
			break
		}
		c, ok := pearson(x[:len(x)-lag], y[lag:])
		if !ok {
			continue
		}
		if math.Abs(c) > bestAbs {
			bestAbs = math.Abs(c)
			best = lag
		}
	}
	return best
}

func alignLag(x, y []float64, controls [][]float64, lag int) ([]float64, []float64, [][]float64) {
	if lag <= 0 {
		return x, y, controls
	}
	if lag >= len(x) {
		lag = 0
	}
	aligned := make([][]float64, len(controls))
	for i, col := range controls {
		if len(col) > lag {
			aligned[i] = col[lag:]
		} else {
			aligned[i] = col
		}
	}
	return x[:len(x)-lag], y[lag:], aligned
}

// RankRootCauses scores candidate causes of target using graph parents and refuted effects.
func RankRootCauses(series map[string][]float64, graph Graph, target string) []map[string]any {
	type scored struct {
		name  string
		score float64
		lag   int
		p     float64
		eff   float64
	}
	parents := map[string]Edge{}
	for _, e := range graph.Edges {
		if e.Target != target {
			continue
		}
		prev, ok := parents[e.Source]
		if !ok || e.PValue < prev.PValue {
			parents[e.Source] = e
		}
	}
	var ranked []scored
	for name, edge := range parents {
		controls := otherParents(parents, name)
		eff, err := EstimateEffectLag(series, name, target, controls, edge.Lag)
		if err != nil {
			continue
		}
		score := math.Abs(eff.Estimate) * (1 - edge.PValue)
		if !eff.Survived {
			score *= 0.25
		}
		ranked = append(ranked, scored{name: name, score: score, lag: edge.Lag, p: edge.PValue, eff: eff.Estimate})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].name < ranked[j].name
	})
	out := make([]map[string]any, 0, len(ranked))
	for _, row := range ranked {
		out = append(out, map[string]any{"cause": row.name, "score": round6(row.score), "lag": row.lag, "p_value": round6(row.p), "effect": round6(row.eff)})
	}
	return out
}

// CorrelationBaseline ranks causes of target by absolute contemporaneous correlation.
func CorrelationBaseline(series map[string][]float64, target string) []string {
	y := series[target]
	type scored struct {
		name string
		c    float64
	}
	var rows []scored
	for name, xs := range series {
		if name == target {
			continue
		}
		c, _ := pearson(xs, y)
		rows = append(rows, scored{name: name, c: math.Abs(c)})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].c != rows[j].c {
			return rows[i].c > rows[j].c
		}
		return rows[i].name < rows[j].name
	})
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.name
	}
	return out
}

func partialLagged(series map[string][]float64, source, target string, lag int, nodes []string) (float64, float64) {
	y := series[target][lag:]
	x := series[source][:len(series[source])-lag]
	controls := [][]float64{}
	for _, name := range nodes {
		if name == source || name == target {
			continue
		}
		controls = append(controls, series[name][:len(series[name])-lag])
	}
	rx := residualize(x, controls)
	ry := residualize(y, controls)
	corr, _ := pearson(rx, ry)
	p := corrPValue(corr, len(rx)-len(controls))
	return corr, p
}

func residualize(y []float64, controls [][]float64) []float64 {
	if len(controls) == 0 {
		return append([]float64{}, y...)
	}
	beta := olsMulti(y, controls)
	out := make([]float64, len(y))
	for i := range y {
		pred := beta[0]
		for j, col := range controls {
			pred += beta[j+1] * col[i]
		}
		out[i] = y[i] - pred
	}
	return out
}

func olsEffect(y, x []float64, controls [][]float64) (float64, float64) {
	cols := append([][]float64{x}, controls...)
	beta := olsMulti(y, cols)
	if len(beta) < 2 {
		return 0, 1
	}
	resid := residualize(y, cols)
	n := float64(len(y))
	k := float64(len(cols) + 1)
	sse := 0.0
	for _, r := range resid {
		sse += r * r
	}
	dof := n - k
	if dof < 1 {
		dof = 1
	}
	sigma2 := sse / dof
	// Approximate se from treatment variance after controls.
	rx := residualize(x, controls)
	ssx := 0.0
	for _, v := range rx {
		ssx += v * v
	}
	if ssx == 0 {
		return beta[1], 1
	}
	se := math.Sqrt(sigma2 / ssx)
	if se == 0 {
		return beta[1], 0
	}
	z := math.Abs(beta[1] / se)
	p := math.Erfc(z / math.Sqrt2)
	return beta[1], p
}

func olsMulti(y []float64, cols [][]float64) []float64 {
	k := len(cols) + 1
	xtx := make([][]float64, k)
	xty := make([]float64, k)
	for i := 0; i < k; i++ {
		xtx[i] = make([]float64, k)
	}
	for r := range y {
		row := make([]float64, k)
		row[0] = 1
		for j, col := range cols {
			row[j+1] = col[r]
		}
		for i := 0; i < k; i++ {
			xty[i] += row[i] * y[r]
			for j := 0; j < k; j++ {
				xtx[i][j] += row[i] * row[j]
			}
		}
	}
	return solve(xtx, xty)
}

func solve(a [][]float64, b []float64) []float64 {
	n := len(b)
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = append(append([]float64{}, a[i]...), b[i])
	}
	for i := 0; i < n; i++ {
		pivot := i
		for r := i + 1; r < n; r++ {
			if math.Abs(m[r][i]) > math.Abs(m[pivot][i]) {
				pivot = r
			}
		}
		m[i], m[pivot] = m[pivot], m[i]
		if math.Abs(m[i][i]) < 1e-12 {
			continue
		}
		div := m[i][i]
		for c := i; c <= n; c++ {
			m[i][c] /= div
		}
		for r := 0; r < n; r++ {
			if r == i {
				continue
			}
			f := m[r][i]
			for c := i; c <= n; c++ {
				m[r][c] -= f * m[i][c]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = m[i][n]
	}
	return out
}

func pearson(xs, ys []float64) (float64, bool) {
	if len(xs) == 0 || len(xs) != len(ys) {
		return 0, false
	}
	mx, my := mean(xs), mean(ys)
	num, dx, dy := 0.0, 0.0, 0.0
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

func corrPValue(r float64, n int) float64 {
	if n < 4 {
		return 1
	}
	if r > 0.999 {
		r = 0.999
	}
	if r < -0.999 {
		r = -0.999
	}
	z := 0.5 * math.Log((1+r)/(1-r)) * math.Sqrt(float64(n-3))
	return math.Erfc(math.Abs(z) / math.Sqrt2)
}

func controlMatrix(series map[string][]float64, controls []string, n int) [][]float64 {
	out := make([][]float64, 0, len(controls))
	for _, name := range controls {
		vals := series[name]
		if len(vals) != n {
			continue
		}
		out = append(out, vals)
	}
	return out
}

func trimControls(cols [][]float64, n int) [][]float64 {
	out := make([][]float64, len(cols))
	for i, col := range cols {
		if len(col) < n {
			out[i] = col
			continue
		}
		out[i] = col[:n]
	}
	return out
}

func shuffleCopy(x []float64) []float64 {
	out := append([]float64{}, x...)
	// Deterministic Fisher-Yates with a fixed LCG so tests stay stable.
	state := uint64(17)
	for i := len(out) - 1; i > 0; i-- {
		state = state*6364136223846793005 + 1
		j := int(state % uint64(i+1))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func randomCause(n int) []float64 {
	out := make([]float64, n)
	state := uint64(29)
	for i := 0; i < n; i++ {
		state = state*6364136223846793005 + 1
		out[i] = float64(state%1000) / 1000
	}
	return out
}

func otherParents(parents map[string]Edge, skip string) []string {
	var out []string
	for name := range parents {
		if name != skip {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// GraphMap converts a graph into a JSON-friendly map.
func (g Graph) GraphMap() map[string]any {
	edges := make([]map[string]any, 0, len(g.Edges))
	for _, e := range g.Edges {
		edges = append(edges, map[string]any{"source": e.Source, "target": e.Target, "lag": e.Lag, "corr": e.Corr, "p_value": e.PValue})
	}
	return map[string]any{"edges": edges, "nodes": g.Nodes, "max_lag": g.MaxLag, "alpha": g.Alpha, "n": g.N, "method": g.Method}
}

// EffectMap converts an effect estimate into a JSON-friendly map.
func (e Effect) EffectMap() map[string]any {
	refs := make([]map[string]any, 0, len(e.Refutations))
	for _, r := range e.Refutations {
		refs = append(refs, map[string]any{"kind": r.Kind, "estimate": r.Estimate, "passed": r.Passed, "detail": r.Detail})
	}
	return map[string]any{
		"treatment": e.Treatment, "outcome": e.Outcome, "estimate": e.Estimate, "p_value": e.PValue,
		"n": e.N, "refutations": refs, "survived": e.Survived, "controls": e.Controls,
	}
}
