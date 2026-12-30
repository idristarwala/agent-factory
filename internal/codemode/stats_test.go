package codemode_test

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/learning"
)

func TestStatsReferenceValues(t *testing.T) {
	script := `
xs = [1.0, 2.0, 3.0, 4.0]
ys = [2.0, 4.0, 6.0, 8.0]
result = {
  "count": stats.count(xs),
  "mean": stats.mean(xs),
  "median": stats.median(xs),
  "stdev": stats.stdev(xs),
  "q50": stats.quantile(xs, 0.5),
  "corr": stats.correlation(xs, ys),
  "trend": stats.trend(xs, ys),
  "sign": stats.sign_test(ys, xs),
}
`
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	result, _ := value["result"].(map[string]any)
	if fmtCount(result["count"]) != 4 {
		t.Fatalf("count=%#v", result["count"])
	}
	if math.Abs(asF(result["mean"])-2.5) > 1e-9 {
		t.Fatalf("mean=%v", result["mean"])
	}
	if math.Abs(asF(result["median"])-2.5) > 1e-9 {
		t.Fatalf("median=%v", result["median"])
	}
	if math.Abs(asF(result["corr"])-1) > 1e-9 {
		t.Fatalf("corr=%v", result["corr"])
	}
	trend, _ := result["trend"].(map[string]any)
	if math.Abs(asF(trend["slope"])-2) > 1e-9 {
		t.Fatalf("slope=%v", trend["slope"])
	}
}

func TestCodeModeBinomialMatchesLearningTail(t *testing.T) {
	cases := [][2]int{{0, 0}, {1, 1}, {53, 100}, {10, 10}, {61, 120}, {90, 100}, {500, 1000}, {1, 10000}}
	for _, tc := range cases {
		k, n := tc[0], tc[1]
		script := fmt.Sprintf(`result = stats.binomial(%d, %d)`, k, n)
		got, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits())
		if err != nil {
			t.Fatalf("binomial(%d,%d): %v", k, n, err)
		}
		value, _ := got.Value.(map[string]any)
		p := asF(value["result"])
		want := learning.BinomialTail(k, n)
		if math.Abs(p-want) > 1e-12 {
			t.Fatalf("CodeMode binomial(%d,%d)=%.16g learning=%.16g", k, n, p, want)
		}
		if !learning.ValidPValue(p) {
			t.Fatalf("CodeMode binomial(%d,%d)=%v is not a valid p-value", k, n, p)
		}
	}
	// 53 better / 47 worse is chance on the shared one-sided tail.
	if math.Abs(learning.BinomialTail(53, 100)-0.30865) > 1e-4 {
		t.Fatalf("shared tail drifted: %v", learning.BinomialTail(53, 100))
	}
	script := `
xs = [1.0, 1.0, 1.0, 0.0, 0.0]
ys = [0.0, 0.0, 0.0, 1.0, 1.0]
result = stats.sign_test(xs, ys)
`
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	sign, _ := value["result"].(map[string]any)
	want := learning.TwoSidedBinomial(3, 2)
	if math.Abs(asF(sign["p_value"])-want) > 1e-12 {
		t.Fatalf("sign_test p=%v want two-sided %v (%#v)", sign["p_value"], want, sign)
	}
	if math.Abs(want-1.0) > 1e-12 {
		t.Fatalf("3 vs 2 two-sided p should be 1, got %v", want)
	}
}

func TestStatsRejectEmptyNaNAndMismatch(t *testing.T) {
	cases := []string{
		`result = stats.mean([])`,
		`result = stats.mean([1.0, None])`,
		`result = stats.correlation([1.0, 2.0], [1.0])`,
		`result = stats.stdev([1.0])`,
	}
	for _, script := range cases {
		if _, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits()); err == nil {
			t.Fatalf("expected error for %s", script)
		}
	}
}

func TestStatsSummarizeThousandsOfRows(t *testing.T) {
	for _, n := range []int{100, 500, 5000} {
		script := fmt.Sprintf(`
xs = []
for i in range(%d):
    xs.append(float(i))
result = {"n": stats.count(xs), "mean": stats.mean(xs), "median": stats.median(xs)}
`, n)
		got, err := codemode.Run(context.Background(), script, nil, nil, codemode.AnalyticsLimits())
		if err != nil {
			t.Fatalf("%d rows: %v", n, err)
		}
		value, _ := got.Value.(map[string]any)
		if fmtCount(value["n"]) != n {
			t.Fatalf("%d rows result=%#v steps=%d", n, got.Value, got.Steps)
		}
		t.Logf("rows=%d steps=%d", n, got.Steps)
	}
}

func TestStatsRowCapAndSandboxStayBounded(t *testing.T) {
	script := `
xs = []
for i in range(50):
    xs.append(float(i))
result = stats.mean(xs)
`
	_, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{MaxRows: 10, MaxSteps: 100000, Timeout: time.Second, MemoryMB: 8})
	if err == nil || !strings.Contains(err.Error(), "row") {
		t.Fatalf("expected row cap, err=%v", err)
	}
	start := time.Now()
	_, err = codemode.EvalPure(context.Background(), "result = stats.mean([1.0, 2.0])\nfor i in range(100000000):\n    pass", nil, codemode.Limits{MaxSteps: 2000, Timeout: 400 * time.Millisecond, MemoryMB: 8})
	if err == nil {
		t.Fatal("expected gas or timeout")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("sandbox ran too long: %s", time.Since(start))
	}
	if _, err := codemode.EvalPure(context.Background(), `result = open("/etc/passwd")`, nil, codemode.Limits{}); err == nil {
		t.Fatal("open must stay refused")
	}
}

func TestGroupByAggregate(t *testing.T) {
	script := `
rows = [{"store": "n", "sales": 2.0}, {"store": "n", "sales": 4.0}, {"store": "s", "sales": 0.0}]
result = stats.group_by(rows, "store", "sales", "mean")
`
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	result, _ := value["result"].(map[string]any)
	if math.Abs(asF(result["n"])-3) > 1e-9 {
		t.Fatalf("group mean=%#v", result)
	}
}

func TestStatsHypothesisTestsMatchLearningAndSciPy(t *testing.T) {
	script := `
xs = [1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0]
ys = [2.0, 3.0, 4.0, 5.0, 8.0, 9.0, 10.0, 12.0]
result = {
  "welch": stats.welch_t(xs, ys),
  "mw": stats.mann_whitney(xs, ys),
  "fisher": stats.fisher_exact(8, 2, 1, 5),
  "d": stats.cohens_d(xs, ys),
  "cliff": stats.cliffs_delta(xs, ys),
  "bh": stats.bh([0.001, 0.008, 0.039, 0.041, 0.042, 0.06, 0.074, 0.205]),
  "by": stats.benjamini_yekutieli([0.001, 0.008, 0.039, 0.041, 0.042, 0.06, 0.074, 0.205]),
  "perm": stats.permutation(xs, ys, 199, 13),
  "ebh": stats.e_bh([1e-12, 0.8, 0.9], 0.05),
}
`
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.AnalyticsLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	result, _ := value["result"].(map[string]any)
	a := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	b := []float64{2, 3, 4, 5, 8, 9, 10, 12}
	if math.Abs(asF(result["welch"])-learning.WelchTTest(a, b)) > 1e-12 {
		t.Fatalf("welch=%v", result["welch"])
	}
	if math.Abs(asF(result["welch"])-0.1938636888635604) > 1e-9 {
		t.Fatalf("welch scipy mismatch %v", result["welch"])
	}
	if math.Abs(asF(result["mw"])-learning.MannWhitneyU(a, b)) > 1e-12 {
		t.Fatalf("mw=%v", result["mw"])
	}
	if math.Abs(asF(result["fisher"])-0.034965034965034975) > 1e-9 {
		t.Fatalf("fisher=%v", result["fisher"])
	}
	if math.Abs(asF(result["d"])-learning.CohenD(a, b)) > 1e-12 {
		t.Fatalf("d=%v", result["d"])
	}
	if math.Abs(asF(result["cliff"])-(-0.359375)) > 1e-12 {
		t.Fatalf("cliff=%v", result["cliff"])
	}
	bh, _ := result["bh"].([]any)
	if len(bh) != 8 || math.Abs(asF(bh[0])-0.008) > 1e-12 {
		t.Fatalf("bh=%#v", result["bh"])
	}
	by, _ := result["by"].([]any)
	if len(by) != 8 || math.Abs(asF(by[0])-0.02174285714285714) > 1e-9 {
		t.Fatalf("by=%#v", result["by"])
	}
	if !learning.ValidPValue(asF(result["perm"])) {
		t.Fatalf("perm=%v", result["perm"])
	}
	ebh, _ := result["ebh"].([]any)
	if len(ebh) != 3 || ebh[0] != true {
		t.Fatalf("ebh=%#v", result["ebh"])
	}
}

func asF(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return math.NaN()
	}
}

func TestStatsChargePermutationAndCliffsDeltaWork(t *testing.T) {
	run := func(script string) error {
		_, err := codemode.EvalPure(context.Background(), "xs = [float(i) for i in range(4000)]\nresult = "+script, nil, codemode.AnalyticsLimits())
		return err
	}
	if err := run("stats.permutation(xs[:20], xs[20:40], -5)"); err == nil || !strings.Contains(err.Error(), "n_perm") {
		t.Fatalf("a negative count must be refused, got %v", err)
	}
	// The resample count is capped before it is charged, so a large request on a
	// small sample still runs.
	if err := run("stats.permutation(xs[:20], xs[20:40], 1000000)"); err != nil {
		t.Fatalf("a small sample must run at the cap: %v", err)
	}
	if err := run("stats.cliffs_delta(xs[:500], xs[500:1000])"); err != nil {
		t.Fatalf("a small contrast must run: %v", err)
	}
	// The bill comes before the work, so one call over the budget is refused
	// without running it.
	limits := codemode.AnalyticsLimits()
	limits.MaxSteps = 200000
	for _, script := range []string{"stats.permutation(xs, xs, 4999)", "stats.cliffs_delta(xs, xs)"} {
		_, err := codemode.EvalPure(context.Background(), "xs = [float(i) for i in range(4000)]\nresult = "+script, nil, limits)
		if err == nil || !strings.Contains(err.Error(), "step budget") {
			t.Fatalf("%s must exhaust the step budget, got %v", script, err)
		}
	}
}

func TestStatsFisherExactRefusesAndChargesLargeTables(t *testing.T) {
	run := func(call string) (any, error) {
		got, err := codemode.EvalPure(context.Background(), "result = "+call, nil, codemode.AnalyticsLimits())
		if err != nil {
			return nil, err
		}
		return got.Value.(map[string]any)["result"], nil
	}
	for call, want := range map[string]string{
		"stats.fisher_exact(100000000, 100000000, 100000000, 100000000)":     "step budget",
		"stats.fisher_exact(9000000000000000000, 1, 1, 9000000000000000000)": "counts must be",
		"stats.fisher_exact(-1, 2, 3, 4)":                                    "counts must be",
		"stats.fisher_exact(3000000, 3000000, 3000000, 3000000)":             "step budget",
	} {
		if _, err := run(call); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: want %q, got %v", call, want, err)
		}
	}
	// A large table with a small cell sums few terms and stays cheap.
	for call, want := range map[string]float64{
		"stats.fisher_exact(3, 1, 1, 3)":             learning.FisherExactTwoSided(3, 1, 1, 3),
		"stats.fisher_exact(5, 1000000, 9, 1000000)": learning.FisherExactTwoSided(5, 1000000, 9, 1000000),
	} {
		got, err := run(call)
		if err != nil || asF(got) != want {
			t.Fatalf("%s = %v, want %v (%v)", call, got, want, err)
		}
	}
}
