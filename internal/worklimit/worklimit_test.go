package worklimit

import (
	"math"
	"strings"
	"testing"
)

func TestLoadUsesDefaultsAndOverrides(t *testing.T) {
	got, err := Load()
	if err != nil || got.Points != DefaultPoints || got.Records != DefaultRecords || got.OutputRows != DefaultOutputRows || got.Operations != DefaultOperations {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	t.Setenv(PointsEnv, "200000")
	t.Setenv(RecordsEnv, " 500000 ")
	got, err = Load()
	if err != nil || got.Points != 200000 || got.Records != 500000 || got.OutputRows != DefaultOutputRows {
		t.Fatalf("overrides = %+v, %v", got, err)
	}
}

func TestLoadRefusesABadValue(t *testing.T) {
	for _, bad := range []string{"0", "-5", "many", "1.5"} {
		t.Setenv(OperationsEnv, bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), OperationsEnv) {
			t.Fatalf("%q: err = %v", bad, err)
		}
	}
}

func TestWorkEstimatesDoNotWrap(t *testing.T) {
	for name, ops := range map[string]int{
		"changepoint": ChangepointOps(math.MaxInt / 2), "subsequence": SubsequenceOps(math.MaxInt/2, 1000),
		"localize": LocalizeOps(math.MaxInt/2, 16), "graph": CausalGraphOps(math.MaxInt/2, 24, 3), "effect": CausalEffectOps(math.MaxInt/2, 24),
	} {
		if ops < 1<<40 {
			t.Fatalf("%s ops = %d", name, ops)
		}
	}
}

// The default limits must still accept the longest series with the usual window.
func TestDefaultsAcceptTheLongestSeries(t *testing.T) {
	lim, _ := Load()
	if err := lim.CheckOperations("x", SubsequenceOps(DefaultPoints, 168)); err != nil {
		t.Fatal(err)
	}
	if err := lim.CheckOperations("x", ChangepointOps(DefaultPoints)); err != nil {
		t.Fatal(err)
	}
}
