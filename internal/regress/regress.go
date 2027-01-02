// Package regress fits linear and generalized linear models with fixed effects,
// a ridge penalty, and standard errors that allow for related rows.
package regress

import (
	"context"
	"fmt"
	"math"
)

// The families a model can have.
const (
	Gaussian = "gaussian"
	Poisson  = "poisson"
	Binomial = "binomial"
)

const (
	// MaxColumns and MaxRows bound the memory and time of one fit.
	MaxColumns = 64
	MaxRows    = 500_000

	maxIterations = 60
	tolerance     = 1e-9
	// redundant is the share of a column that the earlier columns must leave
	// unexplained. Below it the column repeats them and is dropped.
	redundant = 1e-9
)

// Data is one regression problem. Rows of X match Y. Fixed holds one code for
// each row and effect, such as the store and the week, which are held constant
// without a column for every store. Cluster groups rows that are related.
type Data struct {
	Names   []string
	X       [][]float64
	Y       []float64
	Fixed   [][]int
	Cluster []int
}

// Options choose the model.
type Options struct {
	Family string
	// Ridge shrinks the coefficients, on standardized columns. It trades a little
	// bias for stability when columns move together.
	Ridge float64
}

// Coef is one coefficient with its 95% interval.
type Coef struct {
	Name     string  `json:"name"`
	Estimate float64 `json:"estimate"`
	SE       float64 `json:"se"`
	Low      float64 `json:"low"`
	High     float64 `json:"high"`
	PValue   float64 `json:"p_value"`
}

// Fit is a fitted model.
type Fit struct {
	Family   string  `json:"family"`
	Coefs    []Coef  `json:"coefficients"`
	Rows     int     `json:"rows"`
	Clusters int     `json:"clusters,omitempty"`
	FreeRows int     `json:"free_rows"`
	R2       float64 `json:"r2,omitempty"`
	Ridge    float64 `json:"ridge,omitempty"`
	// Dropped names columns that the others, or the fixed effects, already explain.
	Dropped   []string  `json:"dropped,omitempty"`
	Residuals []float64 `json:"-"`
}

// Coef returns a coefficient by name.
func (f Fit) Coef(name string) (Coef, bool) {
	for _, c := range f.Coefs {
		if c.Name == name {
			return c, true
		}
	}
	return Coef{}, false
}

// Run fits the model. An intercept is added when there are no fixed effects.
func Run(ctx context.Context, d Data, opt Options) (Fit, error) {
	if opt.Family == "" {
		opt.Family = Gaussian
	}
	if err := check(d, opt); err != nil {
		return Fit{}, err
	}
	n := len(d.Y)
	fixed := make([]effect, 0, len(d.Fixed)+1)
	if len(d.Fixed) == 0 {
		fixed = append(fixed, newEffect(make([]int, n)))
	}
	for _, codes := range d.Fixed {
		fixed = append(fixed, newEffect(codes))
	}
	cols := columns(d.X, len(d.Names))
	weights, work := make([]float64, n), append([]float64{}, d.Y...)
	for i := range weights {
		weights[i] = 1
	}
	var fit solved
	var err error
	if opt.Family == Gaussian {
		if fit, err = solve(ctx, cols, work, weights, fixed, opt.Ridge); err != nil {
			return Fit{}, err
		}
	} else if fit, err = reweight(ctx, cols, d.Y, weights, fixed, opt); err != nil {
		return Fit{}, err
	}
	return report(d, opt, fit, weights, fixed), nil
}

func check(d Data, opt Options) error {
	switch opt.Family {
	case Gaussian, Poisson, Binomial:
	default:
		return fmt.Errorf("unknown family %q: use gaussian, poisson, or binomial", opt.Family)
	}
	n := len(d.Y)
	switch {
	case n == 0 || len(d.X) != n:
		return fmt.Errorf("the model needs the same number of rows in x and y")
	case n > MaxRows:
		return fmt.Errorf("%d rows are over the limit of %d", n, MaxRows)
	case len(d.Names) == 0 || len(d.Names) > MaxColumns:
		return fmt.Errorf("the model needs 1 to %d columns and has %d", MaxColumns, len(d.Names))
	case d.Cluster != nil && len(d.Cluster) != n:
		return fmt.Errorf("every row needs a cluster")
	case math.IsNaN(opt.Ridge) || math.IsInf(opt.Ridge, 0) || opt.Ridge < 0:
		return fmt.Errorf("the ridge penalty cannot be negative")
	}
	for _, codes := range d.Fixed {
		if len(codes) != n {
			return fmt.Errorf("every row needs a value for each fixed effect")
		}
	}
	for i, row := range d.X {
		if len(row) != len(d.Names) {
			return fmt.Errorf("row %d has %d values for %d columns", i+1, len(row), len(d.Names))
		}
		for _, v := range append([]float64{d.Y[i]}, row...) {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("row %d has a value that is not a finite number", i+1)
			}
		}
		if opt.Family == Poisson && d.Y[i] < 0 || opt.Family == Binomial && (d.Y[i] < 0 || d.Y[i] > 1) {
			return fmt.Errorf("row %d has an outcome of %v, which a %s model does not allow", i+1, d.Y[i], opt.Family)
		}
	}
	return nil
}

func columns(rows [][]float64, p int) [][]float64 {
	out := make([][]float64, p)
	for j := range out {
		out[j] = make([]float64, len(rows))
		for i, row := range rows {
			out[j][i] = row[j]
		}
	}
	return out
}

// effect is one fixed effect with its codes renumbered from zero.
type effect struct {
	of []int
	n  int
}

func newEffect(codes []int) effect {
	out := effect{of: make([]int, len(codes))}
	seen := map[int]int{}
	for i, code := range codes {
		at, ok := seen[code]
		if !ok {
			at = len(seen)
			seen[code] = at
		}
		out.of[i] = at
	}
	out.n = len(seen)
	return out
}

// demean takes the weighted mean of every level out of a column. With more than
// one effect it goes round until nothing moves.
func demean(ctx context.Context, col, weights []float64, fixed []effect) error {
	scale := 0.0
	for _, v := range col {
		scale = math.Max(scale, math.Abs(v))
	}
	for round := 0; round < 2000; round++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		moved := 0.0
		for _, e := range fixed {
			sum, weight := make([]float64, e.n), make([]float64, e.n)
			for i, v := range col {
				sum[e.of[i]] += weights[i] * v
				weight[e.of[i]] += weights[i]
			}
			for k := range sum {
				if weight[k] > 0 {
					sum[k] /= weight[k]
				}
				moved = math.Max(moved, math.Abs(sum[k]))
			}
			for i := range col {
				col[i] -= sum[e.of[i]]
			}
		}
		if len(fixed) == 1 || moved <= 1e-10*scale {
			return nil
		}
	}
	return fmt.Errorf("the fixed effects did not settle: use fewer of them")
}

type solved struct {
	beta    []float64
	kept    []int
	cols    [][]float64 // demeaned, kept columns only
	inverse [][]float64 // of the penalized normal equations
	resid   []float64   // of the demeaned problem
	total   float64
}

// solve is weighted least squares with the fixed effects taken out.
func solve(ctx context.Context, cols [][]float64, y, weights []float64, fixed []effect, ridge float64) (solved, error) {
	out := solved{beta: make([]float64, len(cols))}
	target := append([]float64{}, y...)
	if err := demean(ctx, target, weights, fixed); err != nil {
		return out, err
	}
	all := make([][]float64, len(cols))
	gram := make([][]float64, len(cols))
	for j, col := range cols {
		raw := 0.0
		for i, v := range col {
			raw += weights[i] * v * v
		}
		all[j] = append([]float64{}, col...)
		if err := demean(ctx, all[j], weights, fixed); err != nil {
			return out, err
		}
		own := weighted(all[j], all[j], weights)
		if own <= redundant*math.Max(raw, 1e-300) {
			continue
		}
		// What the kept columns leave of this one.
		left := own
		if len(out.kept) > 0 {
			with := make([]float64, len(out.kept))
			for k, at := range out.kept {
				with[k] = weighted(all[j], all[at], weights)
			}
			inv, ok := invert(pick(gram, out.kept))
			if !ok {
				return out, fmt.Errorf("the columns are too alike to tell apart")
			}
			left -= quadratic(inv, with)
		}
		if left <= redundant*own {
			continue
		}
		gram[j] = make([]float64, len(cols))
		for _, at := range out.kept {
			gram[j][at] = weighted(all[j], all[at], weights)
			gram[at][j] = gram[j][at]
		}
		gram[j][j] = own
		out.kept = append(out.kept, j)
	}
	if len(out.kept) == 0 {
		return out, fmt.Errorf("no column varies once the fixed effects are held constant")
	}
	normal := pick(gram, out.kept)
	for k := range normal {
		normal[k][k] *= 1 + ridge
	}
	inverse, ok := invert(normal)
	if !ok {
		return out, fmt.Errorf("the columns are too alike to tell apart")
	}
	out.inverse = inverse
	with := make([]float64, len(out.kept))
	for k, at := range out.kept {
		out.cols = append(out.cols, all[at])
		with[k] = weighted(all[at], target, weights)
	}
	out.resid = append([]float64{}, target...)
	for k, at := range out.kept {
		for m := range with {
			out.beta[at] += inverse[k][m] * with[m]
		}
		for i, v := range out.cols[k] {
			out.resid[i] -= out.beta[at] * v
		}
	}
	out.total = weighted(target, target, weights)
	return out, nil
}

// reweight fits a generalized model by repeated weighted least squares. The
// fixed effects stay inside the linear predictor, so zeros in the outcome are fine.
func reweight(ctx context.Context, cols [][]float64, y, weights []float64, fixed []effect, opt Options) (solved, error) {
	n := len(y)
	mean := 0.0
	for _, v := range y {
		mean += v / float64(n)
	}
	if mean <= 0 || opt.Family == Binomial && mean >= 1 {
		return solved{}, fmt.Errorf("the outcome never changes")
	}
	// A level whose outcome is always zero, or always one, has no finite effect
	// and says nothing about the coefficients.
	eta, mu := make([]float64, n), make([]float64, n)
	for i, v := range y {
		mu[i] = (v + mean) / 2
		eta[i] = link(opt.Family, mu[i])
	}
	var fit solved
	last := math.Inf(1)
	work := make([]float64, n)
	for range maxIterations {
		for i := range y {
			slope := mu[i]
			if opt.Family == Binomial {
				slope = mu[i] * (1 - mu[i])
			}
			slope = math.Max(slope, 1e-10)
			weights[i], work[i] = slope, eta[i]+(y[i]-mu[i])/slope
		}
		var err error
		if fit, err = solve(ctx, cols, work, weights, fixed, opt.Ridge); err != nil {
			return solved{}, err
		}
		dev := 0.0
		for i := range y {
			eta[i] = math.Max(-30, math.Min(30, work[i]-fit.resid[i]))
			mu[i] = inverseLink(opt.Family, eta[i])
			dev += deviance(opt.Family, y[i], mu[i])
		}
		if math.Abs(dev-last) <= tolerance*(math.Abs(dev)+0.1) {
			// The score uses the plain residual, which is weight times working residual.
			for i := range y {
				fit.resid[i] = (y[i] - mu[i]) / weights[i]
			}
			return fit, nil
		}
		last = dev
	}
	return solved{}, fmt.Errorf("the %s model did not settle: a column may separate the outcomes completely", opt.Family)
}

func link(family string, mu float64) float64 {
	if family == Binomial {
		return math.Log(mu / (1 - mu))
	}
	return math.Log(mu)
}

func inverseLink(family string, eta float64) float64 {
	if family == Binomial {
		return 1 / (1 + math.Exp(-eta))
	}
	return math.Exp(eta)
}

func deviance(family string, y, mu float64) float64 {
	part := func(a, b float64) float64 {
		if a == 0 {
			return 0
		}
		return a * math.Log(a/b)
	}
	if family == Binomial {
		return 2 * (part(y, mu) + part(1-y, 1-mu))
	}
	return 2 * (part(y, mu) - (y - mu))
}

func report(d Data, opt Options, fit solved, weights []float64, fixed []effect) Fit {
	n, p := len(d.Y), len(fit.kept)
	// Levels nested in the clusters cost no degrees of freedom in the usual
	// correction, but counting them all keeps the intervals honest.
	levels := 1
	for _, e := range fixed {
		levels += e.n - 1
	}
	free := n - p - levels
	out := Fit{Family: opt.Family, Rows: n, FreeRows: free, Ridge: opt.Ridge, Residuals: fit.resid}
	kept := map[int]bool{}
	for _, at := range fit.kept {
		kept[at] = true
	}
	for j, name := range d.Names {
		if !kept[j] {
			out.Dropped = append(out.Dropped, name)
		}
	}
	if opt.Family == Gaussian && fit.total > 0 {
		out.R2 = math.Max(0, 1-weighted(fit.resid, fit.resid, weights)/fit.total)
	}
	// The sandwich estimator allows the noise to differ between rows and rows of
	// one cluster to move together.
	groups := make([]int, n)
	count := n
	if d.Cluster != nil {
		e := newEffect(d.Cluster)
		groups, count = e.of, e.n
		out.Clusters = count
	} else {
		for i := range groups {
			groups[i] = i
		}
	}
	scores := make([][]float64, count)
	for i := range d.Y {
		g := groups[i]
		if scores[g] == nil {
			scores[g] = make([]float64, p)
		}
		for k := range fit.cols {
			scores[g][k] += weights[i] * fit.cols[k][i] * fit.resid[i]
		}
	}
	meat := square(p)
	for _, s := range scores {
		for a := range s {
			for b := range s {
				meat[a][b] += s[a] * s[b]
			}
		}
	}
	df := float64(free)
	if free >= 1 {
		correction := float64(n) / float64(free)
		if d.Cluster != nil {
			correction = float64(count) / math.Max(1, float64(count-1)) * float64(n-1) / float64(free)
			df = math.Min(df, float64(count-1))
		}
		for a := range meat {
			for b := range meat {
				meat[a][b] *= correction
			}
		}
	}
	cov := multiply(multiply(fit.inverse, meat), fit.inverse)
	for k, at := range fit.kept {
		c := Coef{Name: d.Names[at], Estimate: fit.beta[at], PValue: 1, SE: math.Inf(1), Low: math.Inf(-1), High: math.Inf(1)}
		if df >= 1 {
			c.SE = math.Sqrt(math.Max(cov[k][k], 0))
			half := TQuantile(0.975, df) * c.SE
			c.Low, c.High = c.Estimate-half, c.Estimate+half
			switch {
			case c.SE > 0:
				c.PValue = TTwoSided(c.Estimate/c.SE, df)
			case c.Estimate != 0:
				c.PValue = 0
			}
		}
		out.Coefs = append(out.Coefs, c)
	}
	return out
}

// HoldConstant takes the means of every level of the fixed effects out of each
// column, in place.
func HoldConstant(ctx context.Context, cols [][]float64, fixed [][]int) error {
	if len(fixed) == 0 {
		fixed = [][]int{nil}
	}
	for _, col := range cols {
		weights, effects := make([]float64, len(col)), make([]effect, 0, len(fixed))
		for i := range weights {
			weights[i] = 1
		}
		for _, codes := range fixed {
			if codes == nil {
				codes = make([]int, len(col))
			}
			if len(codes) != len(col) {
				return fmt.Errorf("the fixed effects need one code for each row")
			}
			effects = append(effects, newEffect(codes))
		}
		if err := demean(ctx, col, weights, effects); err != nil {
			return err
		}
	}
	return nil
}
