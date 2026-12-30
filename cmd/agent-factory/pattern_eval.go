package main

import (
	"math"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
)

func runPatternEval() (map[string]any, error) {
	anomaly := evalAnomalyFixtures()
	rcaMetrics := evalRCAFixtures()
	causalMetrics := evalCausalFixtures()
	return map[string]any{
		"anomaly": anomaly,
		"rca":     rcaMetrics,
		"causal":  causalMetrics,
	}, nil
}

func evalAnomalyFixtures() map[string]any {
	type series struct {
		name   string
		values []float64
		labels []int
		period int
	}
	var fixtures []series
	for _, spec := range []struct {
		name   string
		n      int
		period int
		trend  float64
		spikes []int
	}{
		{"trend_season_point", 192, 24, 0.02, []int{40, 111}},
		{"multi_season", 240, 12, 0, []int{55, 180}},
		{"collective", 160, 16, 0, nil},
	} {
		values := make([]float64, spec.n)
		labels := make([]int, spec.n)
		for i := 0; i < spec.n; i++ {
			season := math.Sin(2 * math.Pi * float64(i) / float64(spec.period))
			if spec.name == "multi_season" {
				season += 0.5 * math.Sin(2*math.Pi*float64(i)/24)
			}
			values[i] = 8 + spec.trend*float64(i) + season
		}
		for _, idx := range spec.spikes {
			values[idx] += 14
			labels[idx] = 1
		}
		if spec.name == "collective" {
			for i := 70; i < 82; i++ {
				values[i] += 7
				labels[i] = 1
			}
		}
		fixtures = append(fixtures, series{name: spec.name, values: values, labels: labels, period: spec.period})
	}
	rows := []map[string]any{}
	sumPR, sumROC := 0.0, 0.0
	for _, fx := range fixtures {
		scored := timeseries.ScoreAnomalies(fx.values, []int{fx.period}, 3.5)
		vus := timeseries.VUS(scored.Scores, fx.labels, 0)
		sumPR += vus.VUSPR
		sumROC += vus.VUSROC
		rows = append(rows, map[string]any{"name": fx.name, "vus_pr": vus.VUSPR, "vus_roc": vus.VUSROC, "n": scored.N, "anomalies": len(scored.Point)})
	}
	null := make([]float64, 96)
	for i := range null {
		null[i] = 4 + math.Sin(2*math.Pi*float64(i)/12)
	}
	nullScore := timeseries.ScoreAnomalies(null, []int{12}, 3.5)
	cps := timeseries.PELT(append(repeat(1, 30), append(repeat(8, 30), repeat(2, 30)...)...), 8, 4)
	return map[string]any{
		"series": rows, "mean_vus_pr": round4(sumPR / float64(len(fixtures))), "mean_vus_roc": round4(sumROC / float64(len(fixtures))),
		"null_anomalies": len(nullScore.Point), "pelt_changepoints": len(cps),
		"metric": "vus_pr", "point_adjusted_f1": false,
	}
}

func evalRCAFixtures() map[string]any {
	dims := []string{"store", "category", "region", "channel", "supplier"}
	hits, pred, gold := 0, 0, 0
	dupCompare, dupLocal := 0, 0
	for _, fault := range []map[string]string{
		{"store": "s"},
		{"store": "s", "category": "dairy"},
		{"store": "s", "category": "dairy", "channel": "app"},
	} {
		recs := plantedRCA(fault)
		got, _ := rca.Localize(recs, rca.Options{Dimensions: dims, KPI: "kpi"})
		gold++
		pred += len(got.Causes)
		if hasSlice(got.Causes, fault) {
			hits++
		}
		dupLocal += len(got.Causes)
		dupCompare += overlappingParents(got.Causes) + len(got.Causes)
	}
	null, _ := rca.Localize(plantedRCA(nil), rca.Options{Dimensions: dims, KPI: "kpi"})
	precision, recall := 0.0, 0.0
	if pred > 0 {
		precision = float64(hits) / float64(pred)
	}
	if gold > 0 {
		recall = float64(hits) / float64(gold)
	}
	f1 := 0.0
	if precision+recall > 0 {
		f1 = 2 * precision * recall / (precision + recall)
	}
	return map[string]any{
		"f1": round4(f1), "precision": round4(precision), "recall": round4(recall),
		"null_causes": len(null.Causes), "localized_alerts": dupLocal, "overlapping_alerts": dupCompare,
	}
}

func evalCausalFixtures() map[string]any {
	top1, top3, base1, n := 0, 0, 0, 12
	for i := 0; i < n; i++ {
		series := causalFixture(140, uint64(30+i))
		graph, _ := causal.DiscoverGraph(series, 2, 0.05)
		ranked := causal.RankRootCauses(series, graph, "target")
		if len(ranked) > 0 && ranked[0]["cause"] == "cause" {
			top1++
		}
		for j := 0; j < len(ranked) && j < 3; j++ {
			if ranked[j]["cause"] == "cause" {
				top3++
				break
			}
		}
		corr := causal.CorrelationBaseline(series, "target")
		if len(corr) > 0 && corr[0] == "cause" {
			base1++
		}
	}
	return map[string]any{
		"top1": round4(float64(top1) / float64(n)), "top3": round4(float64(top3) / float64(n)),
		"correlation_top1": round4(float64(base1) / float64(n)), "n": n,
	}
}

func plantedRCA(fault map[string]string) []rca.Record {
	stores := []string{"n", "s"}
	cats := []string{"dairy", "bakery"}
	regions := []string{"east", "west"}
	channels := []string{"app", "web"}
	suppliers := []string{"a", "b"}
	var out []rca.Record
	id := 0
	for _, store := range stores {
		for _, cat := range cats {
			for _, region := range regions {
				for _, channel := range channels {
					for _, supplier := range suppliers {
						id++
						actual := 10.0
						match := fault != nil
						for k, v := range fault {
							got := map[string]string{"store": store, "category": cat, "region": region, "channel": channel, "supplier": supplier}[k]
							if got != v {
								match = false
							}
						}
						if match {
							actual = 1.0
						}
						out = append(out, rca.Record{ID: string(rune('a' + id%26)), Fields: map[string]any{
							"store": store, "category": cat, "region": region, "channel": channel, "supplier": supplier,
							"baseline": 10.0, "actual": actual,
						}})
					}
				}
			}
		}
	}
	return out
}

func hasSlice(causes []rca.Cause, want map[string]string) bool {
	for _, c := range causes {
		if len(c.Slice) != len(want) {
			continue
		}
		ok := true
		for k, v := range want {
			if c.Slice[k] != v {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func overlappingParents(causes []rca.Cause) int {
	n := 0
	for i, a := range causes {
		for j, b := range causes {
			if i == j || len(a.Slice) >= len(b.Slice) {
				continue
			}
			parent := true
			for k, v := range a.Slice {
				if b.Slice[k] != v {
					parent = false
				}
			}
			if parent {
				n++
			}
		}
	}
	return n
}

func causalFixture(n int, seed uint64) map[string][]float64 {
	state := seed
	rnd := func() float64 {
		state = state*6364136223846793005 + 1
		return float64(int(state%2000)-1000) / 1000
	}
	cause := make([]float64, n)
	symptom := make([]float64, n)
	down := make([]float64, n)
	target := make([]float64, n)
	decoy := make([]float64, n)
	for i := 0; i < n; i++ {
		cause[i] = rnd()
		decoy[i] = rnd()
		if i == 0 {
			continue
		}
		symptom[i] = 0.92*cause[i-1] + 0.08*rnd()
		down[i] = 0.92*symptom[i-1] + 0.08*rnd()
		target[i] = 0.9*cause[i-1] + 0.1*rnd()
	}
	return map[string][]float64{"cause": cause, "symptom": symptom, "downstream": down, "target": target, "decoy": decoy}
}

func repeat(v float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }
