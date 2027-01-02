package forecast

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// PanelRow is one SKU-store-time observation.
type PanelRow struct {
	SeriesID string
	Time     int
	Y        float64
	Price    float64
	Promo    float64
	Holiday  float64
	// Features are further numbers known for the period, such as a temperature
	// forecast. Every row must name the same ones.
	Features map[string]float64
}

// PlannedRow holds what was already known about a future period when the
// forecast was made. It never holds an outcome.
type PlannedRow struct {
	SeriesID string // empty applies to every series
	Time     int
	// Values holds price, promo, holiday, and any further feature by name.
	Values map[string]float64
}

// PanelSeries describes one series. New series have no rows, and the
// attributes say which others they resemble.
type PanelSeries struct {
	ID         string
	Attributes map[string]string
}

// PanelInput is everything FitGlobalPanel may use.
type PanelInput struct {
	Rows      []PanelRow
	Planned   []PlannedRow
	Series    []PanelSeries
	Horizon   int
	Cutoff    int
	Quantiles []float64
}

// PanelForecast is a global model forecast for each series.
type PanelForecast struct {
	Engine    string                          `json:"engine"`
	Model     string                          `json:"model"`
	Fallback  bool                            `json:"fallback"`
	Point     map[string][]float64            `json:"point"`
	Quantiles map[string]map[string][]float64 `json:"quantiles,omitempty"`
	// QuantileMethod says what the quantiles were measured on.
	QuantileMethod string               `json:"quantile_method,omitempty"`
	Drivers        []Driver             `json:"drivers"`
	ColdStart      map[string]ColdStart `json:"cold_start,omitempty"`
	// Assumed lists what had to be assumed about the future, because no plan
	// was given.
	Assumed []string `json:"assumed,omitempty"`
	Leakage int      `json:"leakage_events"`
}

// Driver is a global feature attribution: the change in the forecast for a
// typical change of the feature, as a share of the level of a series.
type Driver struct {
	Feature string  `json:"feature"`
	Weight  float64 `json:"weight"`
}

// ColdStart explains a forecast for a series with too little history.
type ColdStart struct {
	Observations int      `json:"observations"`
	Peers        int      `json:"peers"`
	MatchedOn    []string `json:"matched_on,omitempty"`
}

// A series needs a full week plus one day before its own past can be used.
const minPanelHistory = 8

var knownCovariates = []string{"price", "promo", "holiday"}

// panelModel is a ridge model shared by every series. It works in shares of
// each series' own level. In plain units the largest store would decide the
// weekday and promotion effects of the smallest.
type panelModel struct {
	extra []string // further feature names, sorted
	fit   ridgeModel
}

func (m panelModel) names() []string {
	out := []string{"lag1", "lag7", "roll7"}
	for day := 0; day < 7; day++ {
		out = append(out, fmt.Sprintf("dow_%d", day))
	}
	return append(append(out, knownCovariates...), m.extra...)
}

// FitGlobalPanel trains a ridge model across series. Labeled go-fallback-panel,
// never LightGBM.
func FitGlobalPanel(in PanelInput) (PanelForecast, error) {
	if in.Horizon <= 0 {
		in.Horizon = 1
	}
	if in.Horizon > 512 {
		return PanelForecast{}, fmt.Errorf("horizon refuses more than 512 steps")
	}
	if len(in.Rows) == 0 {
		return PanelForecast{}, fmt.Errorf("panel rows are required")
	}
	if len(in.Quantiles) == 0 {
		in.Quantiles = []float64{0.1, 0.5, 0.9}
	}
	all := map[string][]PanelRow{}
	for _, r := range in.Rows {
		if in.Cutoff > 0 && r.Time > in.Cutoff {
			continue // dropped, never used
		}
		all[r.SeriesID] = append(all[r.SeriesID], r)
	}
	extra, err := extraFeatures(all)
	if err != nil {
		return PanelForecast{}, err
	}
	warm := map[string][]PanelRow{}
	end := math.MinInt
	for id, rows := range all {
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Time < rows[j].Time })
		end = max(end, rows[len(rows)-1].Time)
		if len(rows) >= minPanelHistory {
			warm[id] = rows
		}
	}
	model, ok := fitPanel(warm, extra)
	if !ok {
		return PanelForecast{}, fmt.Errorf("not enough panel rows after cutoff")
	}
	origin := end
	if in.Cutoff > 0 {
		origin = in.Cutoff
	}
	plan, err := newPanelPlan(in.Planned, origin, extra)
	if err != nil {
		return PanelForecast{}, err
	}
	attributes := map[string]map[string]string{}
	for _, s := range in.Series {
		attributes[s.ID] = s.Attributes
		if _, seen := all[s.ID]; !seen {
			all[s.ID] = nil
		}
	}

	spread, method := panelSpread(warm, extra, in.Horizon)
	out := PanelForecast{
		Engine: EngineGoFallback, Model: "go-fallback-panel", Fallback: true, QuantileMethod: method,
		Point: map[string][]float64{}, Quantiles: map[string]map[string][]float64{}, Drivers: panelDrivers(model),
	}
	for _, id := range sortedKeys(all) {
		own, size := all[id], seriesNoise(all[id])
		history, start := own, 0
		if len(own) < minPanelHistory {
			var cold ColdStart
			history, cold, size = peerHistory(id, own, warm, attributes, origin)
			if out.ColdStart == nil {
				out.ColdStart = map[string]ColdStart{}
			}
			out.ColdStart[id] = cold
		}
		start = history[len(history)-1].Time + 1
		next := make([]PanelRow, in.Horizon)
		for h := range next {
			row, err := plan.row(id, start+h, history[len(history)-1])
			if err != nil {
				return PanelForecast{}, err
			}
			next[h] = row
		}
		point := model.forecast(history, next)
		out.Point[id] = point
		out.Quantiles[id] = spread.quantiles(point, in.Quantiles, size, true)
	}
	out.Assumed = plan.assumed(warm)
	return out, nil
}

// extraFeatures returns the further feature names. A feature that some rows
// lack is an error, because a missing number is not a zero.
func extraFeatures(all map[string][]PanelRow) ([]string, error) {
	names := map[string]bool{}
	for _, rows := range all {
		for _, r := range rows {
			for name := range r.Features {
				names[name] = true
			}
		}
	}
	out := sortedKeys(names)
	for id, rows := range all {
		for _, r := range rows {
			for _, name := range out {
				if _, ok := r.Features[name]; !ok {
					return nil, fmt.Errorf("feature %s is missing for series %s at time %d", name, id, r.Time)
				}
			}
		}
	}
	return out, nil
}

func fitPanel(series map[string][]PanelRow, extra []string) (panelModel, bool) {
	model := panelModel{extra: extra}
	var x [][]float64
	var y []float64
	for _, id := range sortedKeys(series) {
		rows := series[id]
		level := seriesLevel(rows)
		for i := 7; i < len(rows); i++ {
			x = append(x, model.features(rows[:i], rows[i], level))
			y = append(y, rows[i].Y/level)
		}
	}
	if len(y) < 8 {
		return model, false
	}
	model.fit = fitRidge(x, y, 1)
	return model, true
}

// features describes one period from the rows before it and from what is known
// about the period itself. The day of the week is seven separate switches: as
// one number, the model would have to treat day 6 as six times day 1.
func (m panelModel) features(past []PanelRow, now PanelRow, level float64) []float64 {
	lag1 := past[len(past)-1].Y
	lag7 := lag1
	if len(past) >= 7 {
		lag7 = past[len(past)-7].Y
	}
	recent := past[max(0, len(past)-7):]
	roll := 0.0
	for _, r := range recent {
		roll += r.Y / float64(len(recent))
	}
	out := append(make([]float64, 0, 13+len(m.extra)), lag1/level, lag7/level, roll/level, 0, 0, 0, 0, 0, 0, 0, now.Price, now.Promo, now.Holiday)
	out[3+((now.Time%7)+7)%7] = 1
	for _, name := range m.extra {
		out = append(out, now.Features[name])
	}
	return out
}

// forecast fills in Y for each coming row, one step at a time.
func (m panelModel) forecast(history, next []PanelRow) []float64 {
	past := append(make([]PanelRow, 0, len(history)+len(next)), history...)
	level := seriesLevel(history)
	out := make([]float64, len(next))
	for h, row := range next {
		row.Y = math.Max(0, level*m.fit.predict(m.features(past, row, level)))
		out[h] = row.Y
		past = append(past, row)
	}
	return out
}

func panelDrivers(m panelModel) []Driver {
	out := []Driver{}
	low, high := math.Inf(1), math.Inf(-1)
	for i, name := range m.names() {
		if strings.HasPrefix(name, "dow_") {
			low, high = math.Min(low, m.fit.coef[i]), math.Max(high, m.fit.coef[i])
			continue
		}
		out = append(out, Driver{Feature: name, Weight: m.fit.coef[i] * m.fit.scale[i]})
	}
	out = append(out, Driver{Feature: "dow", Weight: (high - low) / 2})
	sort.SliceStable(out, func(i, j int) bool { return math.Abs(out[i].Weight) > math.Abs(out[j].Weight) })
	return out
}

// panelSpread measures forecast errors on the last part of each series with a
// model that saw only the part before. Without room for that it returns the
// errors of the fitted rows, which are usually too small.
func panelSpread(series map[string][]PanelRow, extra []string, horizon int) (errorSpread, string) {
	const origins = 8
	early := map[string][]PanelRow{}
	for id, rows := range series {
		held := min(horizon+origins-1, len(rows)/3)
		if kept := len(rows) - held; held > 0 && kept >= minPanelHistory {
			early[id] = rows[:kept]
		}
	}
	var errors []stepError
	if model, ok := fitPanel(early, extra); ok {
		for _, id := range sortedKeys(early) {
			rows, size := series[id], seriesNoise(early[id])
			for o := 0; o < origins; o++ {
				from := len(early[id]) + o
				if from >= len(rows) {
					break
				}
				actual := rows[from:min(from+horizon, len(rows))]
				for h, predicted := range model.forecast(rows[:from], actual) {
					errors = append(errors, stepError{step: h, size: (actual[h].Y - predicted) / size})
				}
			}
		}
	}
	if len(errors) >= minSpreadErrors {
		return newErrorSpread(errors, horizon), quantilesBacktest
	}
	errors = nil
	model, _ := fitPanel(series, extra)
	for _, id := range sortedKeys(series) {
		rows, size, level := series[id], seriesNoise(series[id]), seriesLevel(series[id])
		for i := 7; i < len(rows); i++ {
			errors = append(errors, stepError{size: (rows[i].Y - level*model.fit.predict(model.features(rows[:i], rows[i], level))) / size})
		}
	}
	return newErrorSpread(errors, horizon), quantilesInSample
}

// seriesLevel is the average size of the recent values of a series.
func seriesLevel(rows []PanelRow) float64 {
	recent := rows[max(0, len(rows)-56):]
	sum := 0.0
	for _, r := range recent {
		sum += math.Abs(r.Y) / float64(len(recent))
	}
	if sum == 0 {
		return 1
	}
	return sum
}

// seriesNoise is the typical week-on-week change of a series. Errors are
// compared after dividing by it, so a small store does not get the range of a
// large one.
func seriesNoise(rows []PanelRow) float64 {
	sum, n := 0.0, 0
	for i := 7; i < len(rows); i++ {
		d := rows[i].Y - rows[i-7].Y
		sum += d * d
		n++
	}
	if sum == 0 {
		return 1
	}
	return math.Sqrt(sum / float64(n))
}

// peerHistory builds two weeks of history for a series that has too little of
// its own. It follows the average of the most similar series, at the level of
// the rows the new series does have. Real rows replace the built ones.
func peerHistory(id string, own []PanelRow, warm map[string][]PanelRow, attributes map[string]map[string]string, origin int) ([]PanelRow, ColdStart, float64) {
	peers, matched := closestPeers(id, warm, attributes)
	cold := ColdStart{Observations: len(own), Peers: len(peers), MatchedOn: matched}
	last := origin
	if len(own) > 0 {
		last = own[len(own)-1].Time
	}
	const span = 14
	sums, counts := make([]PanelRow, span), make([]float64, span)
	levels, noise := []float64{}, 0.0
	for _, peer := range peers {
		rows := warm[peer]
		recent := rows[max(0, len(rows)-28):]
		level := 0.0
		for _, r := range recent {
			level += r.Y / float64(len(recent))
		}
		levels = append(levels, level)
		noise += seriesNoise(rows) / float64(len(peers))
		for _, r := range recent {
			// Place each peer row in the last two weeks on the same weekday.
			back := (last - r.Time) % span
			if back < 0 {
				back += span
			}
			at := span - 1 - back
			sums[at].Y += r.Y
			sums[at].Price += r.Price
			sums[at].Promo += r.Promo
			sums[at].Holiday += r.Holiday
			counts[at]++
		}
	}
	level := mean(levels)
	built := make([]PanelRow, span)
	for i := range built {
		built[i] = PanelRow{SeriesID: id, Time: last - span + 1 + i, Y: level}
		if counts[i] > 0 {
			built[i].Y = sums[i].Y / counts[i]
			built[i].Price = sums[i].Price / counts[i]
		}
	}
	// Few rows say little about the level, so they count beside the peers.
	const peerWeight = 3.0
	if len(own) > 0 && level > 0 {
		seen, expected := 0.0, 0.0
		for _, r := range own {
			seen += r.Y
			if at := r.Time - (last - span + 1); at >= 0 && at < span {
				expected += built[at].Y
			} else {
				expected += level
			}
		}
		if expected > 0 {
			ratio := (float64(len(own))*seen/expected + peerWeight) / (float64(len(own)) + peerWeight)
			for i := range built {
				built[i].Y *= ratio
			}
			noise *= ratio
		}
	}
	for _, r := range own {
		if at := r.Time - (last - span + 1); at >= 0 && at < span {
			built[at] = r
		}
	}
	// Peers that differ among themselves say less about the new one.
	between := stdev(levels) / math.Sqrt(1+float64(len(own)))
	return built, cold, math.Sqrt(noise*noise + between*between)
}

// closestPeers returns the series that share the most attributes with id. A
// series without a match is compared with all of them.
func closestPeers(id string, warm map[string][]PanelRow, attributes map[string]map[string]string) ([]string, []string) {
	best, peers := 0, []string{}
	shared := map[string]bool{}
	for _, other := range sortedKeys(warm) {
		if other == id {
			continue
		}
		var same []string
		for name, value := range attributes[id] {
			if got, ok := attributes[other][name]; ok && got == value {
				same = append(same, name)
			}
		}
		if len(same) < best {
			continue
		}
		if len(same) > best {
			best, peers, shared = len(same), nil, map[string]bool{}
		}
		peers = append(peers, other)
		for _, name := range same {
			shared[name] = true
		}
	}
	return peers, sortedKeys(shared)
}

// panelPlan looks up what is known about future periods.
type panelPlan struct {
	values  map[string]map[int]map[string]float64
	extra   []string
	missing map[string]bool
}

func newPanelPlan(planned []PlannedRow, origin int, extra []string) (*panelPlan, error) {
	plan := &panelPlan{values: map[string]map[int]map[string]float64{}, extra: extra, missing: map[string]bool{}}
	for _, row := range planned {
		if row.Time <= origin {
			return nil, fmt.Errorf("future row at time %d is not after the forecast origin %d", row.Time, origin)
		}
		for name := range row.Values {
			if !contains(knownCovariates, name) && !contains(extra, name) {
				return nil, fmt.Errorf("future feature %s is not in the history, so its effect is unknown", name)
			}
		}
		at := plan.values[row.SeriesID]
		if at == nil {
			at = map[int]map[string]float64{}
			plan.values[row.SeriesID] = at
		}
		if at[row.Time] != nil {
			return nil, fmt.Errorf("future time %d is given twice for series %q", row.Time, row.SeriesID)
		}
		at[row.Time] = row.Values
	}
	return plan, nil
}

// row returns the plan for one period. A price stays at its last value and a
// promotion or holiday is taken as absent when the plan does not say. Other
// features have no safe default.
func (p *panelPlan) row(id string, time int, last PanelRow) (PanelRow, error) {
	find := func(name string) (float64, bool) {
		for _, who := range []string{id, ""} {
			if v, ok := p.values[who][time][name]; ok {
				return v, true
			}
		}
		p.missing[name] = true
		return 0, false
	}
	out := PanelRow{SeriesID: id, Time: time, Price: last.Price}
	if v, ok := find("price"); ok {
		out.Price = v
	}
	out.Promo, _ = find("promo")
	out.Holiday, _ = find("holiday")
	for _, name := range p.extra {
		v, ok := find(name)
		if !ok {
			return out, fmt.Errorf("future value of %s is missing for series %s at time %d", name, id, time)
		}
		if out.Features == nil {
			out.Features = map[string]float64{}
		}
		out.Features[name] = v
	}
	return out, nil
}

// assumed names the covariates that matter in the history and were not planned
// for every period.
func (p *panelPlan) assumed(series map[string][]PanelRow) []string {
	varies := map[string]bool{}
	var first *PanelRow
	for _, rows := range series {
		for i := range rows {
			r := &rows[i]
			if first == nil {
				first = r
			}
			varies["price"] = varies["price"] || r.Price != first.Price
			varies["promo"] = varies["promo"] || r.Promo != 0
			varies["holiday"] = varies["holiday"] || r.Holiday != 0
		}
	}
	text := map[string]string{
		"price":   "price stays at its last value where no future price was given",
		"promo":   "no promotion where no future promotion was given",
		"holiday": "no holiday where no future holiday was given",
	}
	var out []string
	for _, name := range knownCovariates {
		if p.missing[name] && varies[name] {
			out = append(out, text[name])
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
