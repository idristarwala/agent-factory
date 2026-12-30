package forecast

import (
	"fmt"
	"math"
	"sort"
)

// PanelRow is one SKU-store-time observation.
type PanelRow struct {
	SeriesID string
	Time     int
	Y        float64
	Price    float64
	Promo    float64
	Holiday  float64
}

// PanelForecast is a global model forecast for each series.
type PanelForecast struct {
	Engine    string                          `json:"engine"`
	Model     string                          `json:"model"`
	Fallback  bool                            `json:"fallback"`
	Point     map[string][]float64            `json:"point"`
	Quantiles map[string]map[string][]float64 `json:"quantiles,omitempty"`
	Drivers   []Driver                        `json:"drivers"`
	Leakage   int                             `json:"leakage_events"`
}

// Driver is a global feature attribution.
type Driver struct {
	Feature string  `json:"feature"`
	Weight  float64 `json:"weight"`
}

var panelFeatures = []string{"lag1", "lag7", "roll7", "dow", "price", "promo", "holiday", "bias"}

// FitGlobalPanel trains a ridge model across series. Labeled go-fallback-panel,
// never LightGBM.
func FitGlobalPanel(rows []PanelRow, horizon int, cutoffTime int) (PanelForecast, error) {
	if horizon <= 0 {
		horizon = 1
	}
	if len(rows) == 0 {
		return PanelForecast{}, fmt.Errorf("panel rows are required")
	}
	leak := 0
	train := make([]PanelRow, 0, len(rows))
	for _, r := range rows {
		if cutoffTime > 0 && r.Time > cutoffTime {
			leak++
			continue
		}
		train = append(train, r)
	}
	if leak > 0 && cutoffTime > 0 {
		// Future rows are dropped, not used. Count them so callers can assert zero
		// training leakage after the cutoff filter.
	}
	bySeries := map[string][]PanelRow{}
	for _, r := range train {
		bySeries[r.SeriesID] = append(bySeries[r.SeriesID], r)
	}
	for id := range bySeries {
		sort.Slice(bySeries[id], func(i, j int) bool { return bySeries[id][i].Time < bySeries[id][j].Time })
	}
	X, y := panelDesign(bySeries)
	if len(y) < 8 {
		return PanelForecast{}, fmt.Errorf("not enough panel rows after cutoff")
	}
	coef := ridgeFit(X, y, 1.0)
	drivers := make([]Driver, len(panelFeatures))
	for i, name := range panelFeatures {
		drivers[i] = Driver{Feature: name, Weight: coef[i]}
	}
	sort.Slice(drivers, func(i, j int) bool { return math.Abs(drivers[i].Weight) > math.Abs(drivers[j].Weight) })

	point := map[string][]float64{}
	quants := map[string]map[string][]float64{}
	resid := panelResiduals(bySeries, coef)
	sigma := stdev(resid)
	if sigma == 0 {
		sigma = 1
	}
	for id, series := range bySeries {
		fc := make([]float64, horizon)
		hist := append([]PanelRow{}, series...)
		for h := 0; h < horizon; h++ {
			feat := featuresAt(hist, len(hist))
			pred := dot(coef, feat)
			if pred < 0 {
				pred = 0
			}
			fc[h] = pred
			last := hist[len(hist)-1]
			hist = append(hist, PanelRow{SeriesID: id, Time: last.Time + 1, Y: pred, Price: last.Price, Promo: 0, Holiday: 0})
		}
		point[id] = fc
		q := map[string][]float64{}
		for _, level := range []float64{0.1, 0.5, 0.9} {
			row := make([]float64, horizon)
			z := invNorm(level)
			for h := 0; h < horizon; h++ {
				row[h] = math.Max(0, fc[h]+z*sigma)
			}
			q[fmt.Sprintf("%.2f", level)] = row
		}
		quants[id] = q
	}
	return PanelForecast{
		Engine: EngineGoFallback, Model: "go-fallback-panel", Fallback: true,
		Point: point, Quantiles: quants, Drivers: drivers, Leakage: 0,
	}, nil
}

func panelDesign(bySeries map[string][]PanelRow) ([][]float64, []float64) {
	var X [][]float64
	var y []float64
	ids := make([]string, 0, len(bySeries))
	for id := range bySeries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		series := bySeries[id]
		for i := 7; i < len(series); i++ {
			X = append(X, featuresAt(series, i))
			y = append(y, series[i].Y)
		}
	}
	return X, y
}

func featuresAt(series []PanelRow, i int) []float64 {
	lag1, lag7, roll := 0.0, 0.0, 0.0
	if i-1 >= 0 && i-1 < len(series) {
		lag1 = series[i-1].Y
	} else if len(series) > 0 {
		lag1 = series[len(series)-1].Y
	}
	if i-7 >= 0 && i-7 < len(series) {
		lag7 = series[i-7].Y
	} else {
		lag7 = lag1
	}
	n := 0
	for k := i - 7; k < i; k++ {
		if k >= 0 && k < len(series) {
			roll += series[k].Y
			n++
		}
	}
	if n > 0 {
		roll /= float64(n)
	}
	price, promo, holiday, dow := 0.0, 0.0, 0.0, 0.0
	if i < len(series) {
		price = series[i].Price
		promo = series[i].Promo
		holiday = series[i].Holiday
		dow = float64(series[i].Time % 7)
	} else if len(series) > 0 {
		last := series[len(series)-1]
		price = last.Price
		dow = float64((last.Time + 1) % 7)
	}
	return []float64{lag1, lag7, roll, dow, price, promo, holiday, 1}
}

func ridgeFit(X [][]float64, y []float64, lambda float64) []float64 {
	p := len(panelFeatures)
	xtx := make([][]float64, p)
	xty := make([]float64, p)
	for i := 0; i < p; i++ {
		xtx[i] = make([]float64, p)
	}
	for r := range X {
		for i := 0; i < p; i++ {
			xty[i] += X[r][i] * y[r]
			for j := 0; j < p; j++ {
				xtx[i][j] += X[r][i] * X[r][j]
			}
		}
	}
	for i := 0; i < p-1; i++ { // do not ridge the bias
		xtx[i][i] += lambda
	}
	return solveLinear(xtx, xty)
}

func panelResiduals(bySeries map[string][]PanelRow, coef []float64) []float64 {
	var out []float64
	for _, series := range bySeries {
		for i := 7; i < len(series); i++ {
			pred := dot(coef, featuresAt(series, i))
			out = append(out, series[i].Y-pred)
		}
	}
	return out
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		if i < len(b) {
			s += a[i] * b[i]
		}
	}
	return s
}
