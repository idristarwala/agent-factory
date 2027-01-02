package regress

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"testing"
)

func near(t *testing.T, what string, got, want, within float64) {
	t.Helper()
	if math.Abs(got-want) > within {
		t.Fatalf("%s is %v, want %v within %v", what, got, want, within)
	}
}

func fit(t *testing.T, d Data, opt Options) Fit {
	t.Helper()
	got, err := Run(context.Background(), d, opt)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The reference is the worked example of Anscombe's first data set.
func TestLeastSquaresMatchesAKnownExample(t *testing.T) {
	xs := []float64{10, 8, 13, 9, 11, 14, 6, 4, 12, 7, 5}
	ys := []float64{8.04, 6.95, 7.58, 8.81, 8.33, 9.96, 7.24, 4.26, 10.84, 4.82, 5.68}
	d := Data{Names: []string{"x"}, Y: ys}
	for _, x := range xs {
		d.X = append(d.X, []float64{x})
	}
	got := fit(t, d, Options{})
	near(t, "slope", got.Coefs[0].Estimate, 0.5000909, 1e-6)
	near(t, "r2", got.R2, 0.6665425, 1e-6)
}

func TestStudentT(t *testing.T) {
	near(t, "t(0.975, 9)", TQuantile(0.975, 9), 2.2621572, 1e-6)
	near(t, "t(0.975, 1)", TQuantile(0.975, 1), 12.7062047, 1e-5)
	near(t, "p(2, 10)", TTwoSided(2, 10), 0.0733880, 1e-6)
	near(t, "z(0.975)", NormalQuantile(0.975), 1.9599640, 1e-6)
	near(t, "cdf(1)", NormalCDF(1), 0.8413447, 1e-6)
}

// panel has stores and weeks with levels of their own that move with x, so a fit
// without them is badly off.
func panel(seed int64, family string) Data {
	rng := rand.New(rand.NewSource(seed))
	d := Data{Names: []string{"x"}, Fixed: make([][]int, 2)}
	for store := range 30 {
		level := rng.NormFloat64()
		for week := range 20 {
			season := math.Sin(float64(week))
			x := 0.7*level + 0.5*season + 0.5*rng.NormFloat64()
			eta := 1 + level + season - 1.5*x
			y := eta + 0.3*rng.NormFloat64()
			switch family {
			case Poisson:
				y = draw(rng, math.Exp(eta))
			case Binomial:
				y = 0
				if rng.Float64() < 1/(1+math.Exp(-eta)) {
					y = 1
				}
			}
			d.X, d.Y = append(d.X, []float64{x}), append(d.Y, y)
			d.Fixed[0], d.Fixed[1], d.Cluster = append(d.Fixed[0], store), append(d.Fixed[1], week), append(d.Cluster, store)
		}
	}
	return d
}

func draw(rng *rand.Rand, mean float64) float64 {
	limit, product, k := math.Exp(-mean), rng.Float64(), 0.0
	for product > limit {
		product *= rng.Float64()
		k++
	}
	return k
}

func TestFixedEffectsRecoverTheSlope(t *testing.T) {
	d := panel(1, Gaussian)
	got := fit(t, d, Options{})
	near(t, "slope", got.Coefs[0].Estimate, -1.5, 0.1)
	if got.Clusters != 30 || got.Coefs[0].Low > -1.5 || got.Coefs[0].High < -1.5 {
		t.Fatalf("fit = %+v", got)
	}
	// Taking the effects out gives the same slope as a column for each level.
	long := Data{Names: []string{"x"}, Y: d.Y}
	for range 30 + 19 {
		long.Names = append(long.Names, "level")
	}
	for i, row := range d.X {
		full := make([]float64, 50)
		full[0] = row[0]
		full[1+d.Fixed[0][i]] = 1
		if w := d.Fixed[1][i]; w > 0 {
			full[30+w] = 1
		}
		long.X = append(long.X, full)
	}
	near(t, "slope with columns", fit(t, long, Options{}).Coefs[0].Estimate, got.Coefs[0].Estimate, 1e-7)
	d.Fixed = nil
	if plain := fit(t, d, Options{}).Coefs[0].Estimate; math.Abs(plain+1.5) < 0.3 {
		t.Fatalf("the fixture is not confounded: %v", plain)
	}
}

func TestPoissonWithFixedEffectsAllowsZeros(t *testing.T) {
	d := panel(2, Poisson)
	zeros := 0
	for _, y := range d.Y {
		if y == 0 {
			zeros++
		}
	}
	got := fit(t, d, Options{Family: Poisson})
	if zeros < 50 {
		t.Fatalf("the fixture has %d zeros", zeros)
	}
	near(t, "slope", got.Coefs[0].Estimate, -1.5, 0.15)
}

func TestBinomialRecoversTheSlope(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	d := Data{Names: []string{"x"}}
	for range 4000 {
		x, y := rng.NormFloat64(), 0.0
		if rng.Float64() < 1/(1+math.Exp(-(0.5+2*x))) {
			y = 1
		}
		d.X, d.Y = append(d.X, []float64{x}), append(d.Y, y)
	}
	near(t, "slope", fit(t, d, Options{Family: Binomial}).Coefs[0].Estimate, 2, 0.2)
}

func TestRelatedRowsWidenTheInterval(t *testing.T) {
	covered, naive, runs := 0, 0, 200
	for seed := range runs {
		rng := rand.New(rand.NewSource(int64(seed)))
		d := Data{Names: []string{"x"}}
		for g := range 40 {
			x, shared := rng.NormFloat64(), rng.NormFloat64()
			for range 10 {
				d.X, d.Y, d.Cluster = append(d.X, []float64{x}), append(d.Y, x+shared+0.3*rng.NormFloat64()), append(d.Cluster, g)
			}
		}
		if c := fit(t, d, Options{}).Coefs[0]; c.Low <= 1 && c.High >= 1 {
			covered++
		}
		d.Cluster = nil
		if c := fit(t, d, Options{}).Coefs[0]; c.Low <= 1 && c.High >= 1 {
			naive++
		}
	}
	if covered < runs*88/100 || naive > runs*70/100 {
		t.Fatalf("the interval held the truth %d times with clusters and %d without, of %d", covered, naive, runs)
	}
}

func TestRidgeSteadiesColumnsThatMoveTogether(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	d := Data{Names: []string{"a", "b", "copy", "flat"}}
	for range 60 {
		a := rng.NormFloat64()
		b := a + 0.01*rng.NormFloat64()
		d.X = append(d.X, []float64{a, b, 2 * a, 1})
		d.Y = append(d.Y, a+b+rng.NormFloat64())
	}
	plain, ridge := fit(t, d, Options{}), fit(t, d, Options{Ridge: 0.1})
	if strings.Join(plain.Dropped, ",") != "copy,flat" {
		t.Fatalf("dropped %v", plain.Dropped)
	}
	if ridge.Coefs[0].SE > plain.Coefs[0].SE/5 {
		t.Fatalf("ridge did not steady the fit: %v and %v", ridge.Coefs[0].SE, plain.Coefs[0].SE)
	}
	near(t, "sum", ridge.Coefs[0].Estimate+ridge.Coefs[1].Estimate, 2, 0.5)
}

func TestUnusableProblemsAreRefused(t *testing.T) {
	ok := Data{Names: []string{"x"}, X: [][]float64{{1}, {2}, {3}}, Y: []float64{1, 2, 4}}
	for name, change := range map[string]func(d *Data, o *Options){
		"no rows": func(d *Data, _ *Options) { d.X, d.Y = nil, nil }, "family": func(_ *Data, o *Options) { o.Family = "gamma" },
		"ridge": func(_ *Data, o *Options) { o.Ridge = -1 }, "short row": func(d *Data, _ *Options) { d.X = [][]float64{{1}, {}, {3}} },
		"nan": func(d *Data, _ *Options) { d.Y = []float64{1, math.NaN(), 2} }, "negative count": func(d *Data, o *Options) { o.Family, d.Y = Poisson, []float64{1, -1, 2} },
		"flat": func(d *Data, _ *Options) { d.X = [][]float64{{1}, {1}, {1}} }, "fixed": func(d *Data, _ *Options) { d.Fixed = [][]int{{1}} },
		"cluster": func(d *Data, _ *Options) { d.Cluster = []int{1} }, "all zero": func(d *Data, o *Options) { o.Family, d.Y = Poisson, []float64{0, 0, 0} },
		"no columns": func(d *Data, _ *Options) { d.Names = nil },
	} {
		d, o := ok, Options{}
		change(&d, &o)
		if _, err := Run(context.Background(), d, o); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// Three rows and two parameters leave one free row. Two rows leave none.
	d := Data{Names: []string{"x"}, X: [][]float64{{1}, {2}}, Y: []float64{1, 2}}
	if c := fit(t, d, Options{}).Coefs[0]; c.PValue != 1 || !math.IsInf(c.High, 1) {
		t.Fatalf("two rows prove nothing: %+v", c)
	}
	stop, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(stop, ok, Options{}); err == nil {
		t.Fatal("a cancelled fit ran")
	}
}
