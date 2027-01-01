package forecast

import (
	"math"
	"strings"
	"testing"
)

func inventoryAuditSeries() (observed, stock []float64) {
	// A mid-series stockout and a later jump make full-history imputation
	// rewrite the training window. Fold-local imputation cannot see that jump.
	observed = []float64{10, 10, 10, 0, 10, 10, 10, 10, 0, 40, 40, 40}
	stock = []float64{5, 5, 5, 0, 5, 5, 5, 5, 0, 5, 5, 5}
	return observed, stock
}

func inventoryAuditIntermittent() (observed, stock []float64) {
	observed = []float64{0, 0, 4, 0, 0, 0, 5, 0, 0, 3, 0, 0}
	stock = []float64{2, 2, 5, 2, 2, 2, 5, 2, 2, 5, 0, 2}
	return observed, stock
}

func expectedInventoryBacktestMASE(observed, inventory []float64, horizon, origins int, model string) float64 {
	period := DetectPeriod(observed)
	minTrain := max(period*2, 12)
	if minTrain >= len(observed) {
		minTrain = max(4, len(observed)/2)
	}
	sum := 0.0
	used := 0
	for o := 0; o < origins; o++ {
		end := len(observed) - horizon - o*horizon
		if end < minTrain {
			break
		}
		train, actual := inventoryFold(observed, inventory, end, horizon)
		foldPeriod := period
		point := clipNonNeg(forecastCandidate(model, train, horizon, foldPeriod, DetectPeriods(train)))
		var stock []float64
		if len(inventory) == len(observed) {
			stock = inventory
		}
		scoredActual, scoredPoint, _ := observedHoldout(actual, point, observed, stock, end)
		if len(scoredActual) == 0 {
			continue
		}
		sum += MASE(scoredActual, scoredPoint, train, period)
		used++
	}
	if used == 0 {
		return math.NaN()
	}
	return round6(sum / float64(used))
}

func leakedFullHistoryBacktestMASE(observed, inventory []float64, horizon, origins int, model string) float64 {
	full, _, _ := ImputeStockouts(observed, inventory)
	return expectedInventoryBacktestMASE(full, nil, horizon, origins, model)
}

func forecastPoint(t *testing.T, model string, observed, inventory []float64, horizon int) []float64 {
	t.Helper()
	args := map[string]any{"values": asAnySeries(observed), "inventory": asAnySeries(inventory), "horizon": horizon, "model": model}
	var got any
	var err error
	if isIntermittentModel(model) {
		got, err = Handle(ToolForecastIntermittent, args)
	} else {
		got, err = Handle(ToolForecastSeries, args)
	}
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if !strings.Contains(row["model"].(string), model) {
		t.Fatalf("%s forecast labeled %v", model, row["model"])
	}
	return row["point"].([]float64)
}

func TestEveryCandidateUsesFoldLocalImputationAndOwnForecast(t *testing.T) {
	observed, stock := inventoryAuditSeries()
	horizon, origins := 2, 3
	models := []string{"naive", "seasonal_naive", "theta", "arima", "holt_winters", "mstl", "croston", "sba", "tsb"}
	leakedNaive := leakedFullHistoryBacktestMASE(observed, stock, horizon, origins, "naive")
	honestNaive := expectedInventoryBacktestMASE(observed, stock, horizon, origins, "naive")
	if leakedNaive == honestNaive {
		t.Fatalf("fixture does not distinguish leaked imputation: honest=%v leaked=%v", honestNaive, leakedNaive)
	}

	for _, model := range models {
		t.Run(model, func(t *testing.T) {
			got, err := Handle(ToolBacktestForecast, map[string]any{
				"values": asAnySeries(observed), "inventory": asAnySeries(stock),
				"horizon": horizon, "origins": origins, "model": model,
			})
			if err != nil {
				t.Fatal(err)
			}
			want := expectedInventoryBacktestMASE(observed, stock, horizon, origins, model)
			if got.(map[string]any)["mase"].(float64) != want {
				t.Fatalf("backtest mase=%v, want fold-local %v", got.(map[string]any)["mase"], want)
			}
			leaked := leakedFullHistoryBacktestMASE(observed, stock, horizon, origins, model)
			if leaked != want && got.(map[string]any)["mase"].(float64) == leaked {
				t.Fatalf("backtest scored full-history imputation: %v", leaked)
			}

			point := forecastPoint(t, model, observed, stock, horizon)
			full, _, _ := ImputeStockouts(observed, stock)
			period := DetectPeriod(full)
			wantPoint := clipNonNeg(forecastCandidate(model, full, horizon, period, DetectPeriods(full)))
			if len(point) != len(wantPoint) {
				t.Fatalf("point len %d, want %d", len(point), len(wantPoint))
			}
			for i := range point {
				if math.Abs(point[i]-wantPoint[i]) > 1e-9 {
					t.Fatalf("forecast point %v, want %s %v", point, model, wantPoint)
				}
			}
			if model != "holt_winters" {
				hw := clipNonNeg(HoltWinters(full, horizon, period))
				same := true
				for i := range point {
					if math.Abs(point[i]-hw[i]) > 1e-9 {
						same = false
						break
					}
				}
				if same {
					t.Fatalf("%s returned the Holt-Winters forecast %v", model, point)
				}
			}
		})
	}
}

func TestSelectIntermittentForecastMatchesReportedModel(t *testing.T) {
	observed, stock := inventoryAuditIntermittent()
	got, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": asAnySeries(observed), "inventory": asAnySeries(stock), "horizon": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	selected := row["selected"].(string)
	scores := row["scores"].(map[string]float64)
	for _, model := range []string{"croston", "sba", "tsb"} {
		want := intermittentBacktestMASE(observed, stock, 2, model)
		if math.Abs(scores[model]-want) > 1e-12 {
			t.Fatalf("%s score %v, want fold-local %v", model, scores[model], want)
		}
		full, _, _ := ImputeStockouts(observed, stock)
		leaked := intermittentBacktestMASE(full, nil, 2, model)
		if math.Abs(leaked-want) > 1e-12 && math.Abs(scores[model]-leaked) <= 1e-12 {
			t.Fatalf("%s scored full-history imputation %v", model, leaked)
		}
	}

	fc := row["forecast"].(map[string]any)
	point := fc["point"].([]float64)
	want := forecastPoint(t, selected, observed, stock, 2)
	if len(point) != len(want) {
		t.Fatalf("select point %v, want %s %v", point, selected, want)
	}
	for i := range point {
		if math.Abs(point[i]-want[i]) > 1e-9 {
			t.Fatalf("select named %s but returned %v, want %v", selected, point, want)
		}
	}
	if isIntermittentModel(selected) {
		full, _, _ := ImputeStockouts(observed, stock)
		hw := clipNonNeg(HoltWinters(full, 2, DetectPeriod(full)))
		same := true
		for i := range point {
			if math.Abs(point[i]-hw[i]) > 1e-9 {
				same = false
				break
			}
		}
		if same {
			t.Fatalf("select named %s but returned Holt-Winters %v", selected, point)
		}
	}
}
