package forecast

import (
	"fmt"
	"math"
)

// HierarchyNode is one named series in a tree.
type HierarchyNode struct {
	ID       string    `json:"id"`
	Parent   string    `json:"parent,omitempty"`
	Forecast []float64 `json:"forecast"`
}

// ReconcileResult is a coherent MinT (OLS) reconciliation.
type ReconcileResult struct {
	Engine    string               `json:"engine"`
	Method    string               `json:"method"`
	Coherent  bool                 `json:"coherent"`
	MaxAbsGap float64              `json:"max_abs_gap"`
	Forecasts map[string][]float64 `json:"forecasts"`
	NonNeg    bool                 `json:"non_negative"`
	Fallback  bool                 `json:"fallback"`
}

// ReconcileMinT applies OLS MinT on a tree and optional non-negativity.
func ReconcileMinT(nodes []HierarchyNode, nonNeg bool) (ReconcileResult, error) {
	if len(nodes) == 0 {
		return ReconcileResult{}, fmt.Errorf("hierarchy nodes are required")
	}
	horizon := len(nodes[0].Forecast)
	index := map[string]int{}
	for i, n := range nodes {
		if n.ID == "" {
			return ReconcileResult{}, fmt.Errorf("node id is required")
		}
		if len(n.Forecast) != horizon {
			return ReconcileResult{}, fmt.Errorf("all node forecasts must share a horizon")
		}
		if _, ok := index[n.ID]; ok {
			return ReconcileResult{}, fmt.Errorf("node id %s appears more than once", n.ID)
		}
		index[n.ID] = i
	}
	children := map[string][]string{}
	var bottoms []string
	for _, n := range nodes {
		if n.Parent != "" {
			if _, ok := index[n.Parent]; !ok {
				return ReconcileResult{}, fmt.Errorf("unknown parent %s", n.Parent)
			}
			children[n.Parent] = append(children[n.Parent], n.ID)
		}
	}
	if id := cyclicNode(nodes, index); id != "" {
		return ReconcileResult{}, fmt.Errorf("hierarchy has a cycle through %s", id)
	}
	for _, n := range nodes {
		if len(children[n.ID]) == 0 {
			bottoms = append(bottoms, n.ID)
		}
	}
	if len(bottoms) == 0 {
		return ReconcileResult{}, fmt.Errorf("hierarchy has no bottom series")
	}
	m := len(nodes)
	nb := len(bottoms)
	bottomIndex := map[string]int{}
	for i, id := range bottoms {
		bottomIndex[id] = i
	}
	// Summing matrix S: m x nb
	S := make([][]float64, m)
	for i := range S {
		S[i] = make([]float64, nb)
	}
	var fill func(id string) []float64
	memo := map[string][]float64{}
	fill = func(id string) []float64 {
		if v, ok := memo[id]; ok {
			return v
		}
		row := make([]float64, nb)
		if b, ok := bottomIndex[id]; ok {
			row[b] = 1
		} else {
			for _, ch := range children[id] {
				cr := fill(ch)
				for j := 0; j < nb; j++ {
					row[j] += cr[j]
				}
			}
		}
		memo[id] = row
		return row
	}
	for i, n := range nodes {
		S[i] = fill(n.ID)
	}
	// OLS MinT: P = (S'S)^{-1} S'
	sts := matMul(transpose(S), S)
	inv, err := invert(sts)
	if err != nil {
		return ReconcileResult{}, err
	}
	P := matMul(inv, transpose(S)) // nb x m
	out := map[string][]float64{}
	for _, n := range nodes {
		out[n.ID] = make([]float64, horizon)
	}
	maxGap := 0.0
	for h := 0; h < horizon; h++ {
		y := make([]float64, m)
		for i, n := range nodes {
			y[i] = n.Forecast[h]
		}
		b := matVec(P, y)
		if nonNeg {
			for i := range b {
				if b[i] < 0 {
					b[i] = 0
				}
			}
		}
		recon := matVec(S, b)
		for i, n := range nodes {
			out[n.ID][h] = recon[i]
		}
		gap := coherenceGap(nodes, children, out, h)
		if gap > maxGap {
			maxGap = gap
		}
	}
	return ReconcileResult{
		Engine: EngineGoFallback, Method: "mint_ols", Coherent: maxGap < 1e-6,
		MaxAbsGap: maxGap, Forecasts: out, NonNeg: nonNeg, Fallback: true,
	}, nil
}

// cyclicNode returns a node that is its own ancestor, or "". A node has one
// parent, so walking up from each node visits every node once in total.
func cyclicNode(nodes []HierarchyNode, index map[string]int) string {
	walk := make([]int, len(nodes)) // the walk that first reached each node
	for start := range nodes {
		for i := start; ; {
			if walk[i] == start+1 {
				return nodes[i].ID
			}
			if walk[i] != 0 {
				break
			}
			walk[i] = start + 1
			if nodes[i].Parent == "" {
				break
			}
			i = index[nodes[i].Parent]
		}
	}
	return ""
}

func coherenceGap(nodes []HierarchyNode, children map[string][]string, fc map[string][]float64, h int) float64 {
	maxGap := 0.0
	for _, n := range nodes {
		ch := children[n.ID]
		if len(ch) == 0 {
			continue
		}
		sum := 0.0
		for _, id := range ch {
			sum += fc[id][h]
		}
		gap := math.Abs(sum - fc[n.ID][h])
		if gap > maxGap {
			maxGap = gap
		}
	}
	return maxGap
}

func transpose(a [][]float64) [][]float64 {
	if len(a) == 0 {
		return nil
	}
	r, c := len(a), len(a[0])
	out := make([][]float64, c)
	for j := 0; j < c; j++ {
		out[j] = make([]float64, r)
		for i := 0; i < r; i++ {
			out[j][i] = a[i][j]
		}
	}
	return out
}

func matMul(a, b [][]float64) [][]float64 {
	r, k, c := len(a), len(b), len(b[0])
	out := make([][]float64, r)
	for i := 0; i < r; i++ {
		out[i] = make([]float64, c)
		for j := 0; j < c; j++ {
			s := 0.0
			for t := 0; t < k; t++ {
				s += a[i][t] * b[t][j]
			}
			out[i][j] = s
		}
	}
	return out
}

func matVec(a [][]float64, x []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		s := 0.0
		for j := range x {
			s += a[i][j] * x[j]
		}
		out[i] = s
	}
	return out
}

func invert(a [][]float64) ([][]float64, error) {
	n := len(a)
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, 2*n)
		copy(m[i], a[i])
		m[i][n+i] = 1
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
			return nil, fmt.Errorf("singular hierarchy summing matrix")
		}
		div := m[i][i]
		for c := 0; c < 2*n; c++ {
			m[i][c] /= div
		}
		for r := 0; r < n; r++ {
			if r == i {
				continue
			}
			f := m[r][i]
			for c := 0; c < 2*n; c++ {
				m[r][c] -= f * m[i][c]
			}
		}
	}
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = append([]float64{}, m[i][n:]...)
	}
	return out, nil
}
