package timeseries

import "math"

const defaultZThreshold = 3.5

// AnomalyPoint is one scored observation.
type AnomalyPoint struct {
	Index int     `json:"index"`
	Score float64 `json:"score"`
	Kind  string  `json:"kind"`
	Value float64 `json:"value"`
}

// CollectiveAnomaly is a contiguous run of anomalous points.
type CollectiveAnomaly struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Kind  string `json:"kind"`
}

// AnomalyResult is the upgraded score_anomalies payload.
type AnomalyResult struct {
	Threshold     float64             `json:"threshold"`
	Scores        []float64           `json:"scores"`
	Point         []AnomalyPoint      `json:"point"`
	Collective    []CollectiveAnomaly `json:"collective"`
	ChangePoint   int                 `json:"change_point"`
	ChangePoints  []ChangePoint       `json:"change_points"`
	Period        int                 `json:"period"`
	Periods       []int               `json:"periods"`
	ResidualMAD   float64             `json:"residual_mad"`
	Method        string              `json:"method"`
	N             int                 `json:"n"`
	Decomposition Decomposition       `json:"-"`
}

// ScoreAnomalies scores the full series on MSTL residuals with rolling residual MAD.
func ScoreAnomalies(values []float64, periods []int, threshold float64) AnomalyResult {
	n := len(values)
	if threshold <= 0 {
		threshold = defaultZThreshold
	}
	decomp := MSTL(values, periods)
	window := 24
	if len(decomp.Periods) > 0 && decomp.Periods[0] > window {
		window = decomp.Periods[0]
	}
	if window > n && n > 0 {
		window = n
	}
	residScores := RollingResidualMAD(decomp.Residual, window)
	rawMed := Median(values)
	rawMAD := MAD(values)
	scores := make([]float64, n)
	points := make([]AnomalyPoint, 0)
	collective := make([]CollectiveAnomaly, 0)
	runStart := -1
	for i, value := range values {
		rawZ := RobustZ(value, rawMed, rawMAD)
		residZ := residScores[i]
		score := math.Max(rawZ, residZ)
		scores[i] = round6(score)
		kind := ""
		if rawZ >= threshold {
			kind = "point"
		} else if residZ >= threshold {
			kind = "contextual"
		}
		if kind != "" {
			points = append(points, AnomalyPoint{Index: i, Score: scores[i], Kind: kind, Value: round6(value)})
			if runStart < 0 {
				runStart = i
			}
		} else if runStart >= 0 {
			if i-runStart >= 3 {
				collective = append(collective, CollectiveAnomaly{Start: runStart, End: i - 1, Kind: "collective"})
			}
			runStart = -1
		}
	}
	if runStart >= 0 && n-runStart >= 3 {
		collective = append(collective, CollectiveAnomaly{Start: runStart, End: n - 1, Kind: "collective"})
	}
	cps := DetectChangepoints(values, "both", 0)
	first := -1
	if len(cps) > 0 {
		first = cps[0].Index
	}
	period := 0
	if len(decomp.Periods) > 0 {
		period = decomp.Periods[0]
	}
	return AnomalyResult{
		Threshold:     threshold,
		Scores:        scores,
		Point:         points,
		Collective:    collective,
		ChangePoint:   first,
		ChangePoints:  cps,
		Period:        period,
		Periods:       decomp.Periods,
		ResidualMAD:   round6(MAD(decomp.Residual)),
		Method:        "mstl_rolling_residual_mad",
		N:             n,
		Decomposition: decomp,
	}
}

// ScoreMap converts an anomaly result into a JSON-friendly map.
func (r AnomalyResult) ScoreMap() map[string]any {
	points := make([]map[string]any, 0, len(r.Point))
	for _, p := range r.Point {
		points = append(points, map[string]any{"index": p.Index, "score": p.Score, "kind": p.Kind, "value": p.Value})
	}
	collective := make([]map[string]any, 0, len(r.Collective))
	for _, c := range r.Collective {
		collective = append(collective, map[string]any{"start": c.Start, "end": c.End, "kind": c.Kind})
	}
	cps := make([]map[string]any, 0, len(r.ChangePoints))
	for _, c := range r.ChangePoints {
		cps = append(cps, map[string]any{"index": c.Index, "score": c.Score, "kind": c.Kind, "method": c.Method})
	}
	return map[string]any{
		"threshold": r.Threshold, "scores": r.Scores, "point": points, "collective": collective,
		"change_point": r.ChangePoint, "change_points": cps, "period": r.Period, "periods": r.Periods,
		"residual_mad": r.ResidualMAD, "method": r.Method, "n": r.N,
	}
}
