package engine

import (
	"embed"
	"encoding/csv"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/forecast"
)

//go:embed curvedata/*.csv
var curveFiles embed.FS

const (
	curveMonthDays  = 28
	curveWarmupDays = 56
	// curveHistoryDays limits how far back one forecast looks.
	curveHistoryDays = 365
)

// curveSource names one real daily series that the replay can walk through.
type curveSource struct {
	file string
	goal string
}

var curveSources = map[string]curveSource{
	"online-retail":   {file: "online-retail.csv", goal: "Forecast the units an online shop sells each day"},
	"household-power": {file: "household-power.csv", goal: "Forecast the power a household uses each day"},
}

// curveData is a daily series without gaps.
type curveData struct {
	goal   string
	first  time.Time
	values []float64
}

func (d curveData) at(day int) time.Time { return d.first.AddDate(0, 0, day) }

// curvePredictor forecasts one day. It gets the whole series, so a test can
// hand in one that looks ahead and check that the replay notices.
type curvePredictor func(data curveData, day int) (float64, error)

func curveDatasetNames() []string {
	names := make([]string, 0, len(curveSources))
	for name := range curveSources {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func loadCurveData(dataset string) (curveData, error) {
	src, ok := curveSources[dataset]
	if !ok {
		return curveData{}, fmt.Errorf("unknown learning-curve dataset %q; use %s", dataset, strings.Join(curveDatasetNames(), " or "))
	}
	file, err := curveFiles.Open("curvedata/" + src.file)
	if err != nil {
		return curveData{}, err
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return curveData{}, err
	}
	out := curveData{goal: src.goal}
	for i, row := range rows[1:] {
		at, err := time.Parse("2006-01-02", row[0])
		if err != nil {
			return curveData{}, err
		}
		if i == 0 {
			out.first = at
		} else if !at.Equal(out.at(i)) {
			return curveData{}, fmt.Errorf("%s: %s is out of order", src.file, row[0])
		}
		if row[1] == "" {
			// Only earlier days may fill a gap.
			if i < 7 {
				return curveData{}, fmt.Errorf("%s: no earlier week to fill %s", src.file, row[0])
			}
			out.values = append(out.values, out.values[i-7])
			continue
		}
		value, err := strconv.ParseFloat(row[1], 64)
		if err != nil {
			return curveData{}, err
		}
		out.values = append(out.values, value)
	}
	return out, nil
}

// curveWindow picks the days to replay. "stable" is the stretch whose level
// moves least from its first half to its second, "regime" the one whose level
// moves most, and "recent" the last one.
func curveWindow(data curveData, scenario string, days int) (int, error) {
	last := len(data.values) - days
	if last < curveWarmupDays {
		return 0, fmt.Errorf("the series covers at most %d months of replay", (len(data.values)-curveWarmupDays)/curveMonthDays)
	}
	if scenario == "recent" {
		return last, nil
	}
	// The sign says whether the smallest or the largest move wins.
	sign, ok := map[string]float64{"stable": -1, "regime": 1}[scenario]
	if !ok {
		return 0, fmt.Errorf("unknown learning-curve scenario %q; use stable, regime, or recent", scenario)
	}
	best, bestScore := -1, 0.0
	for start := curveWarmupDays; start <= last; start += 7 {
		before := curveMean(data.values[start : start+days/2])
		after := curveMean(data.values[start+days/2 : start+days])
		if before <= 0 || after <= 0 {
			continue
		}
		if score := sign * math.Abs(math.Log(after/before)); best < 0 || score > bestScore {
			best, bestScore = start, score
		}
	}
	if best < 0 {
		return 0, fmt.Errorf("the series has no stretch with a positive level")
	}
	return best, nil
}

func curveMean(values []float64) float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}
	return total / float64(max(len(values), 1))
}

// forecastCurveDay asks the forecasting engine for one day and gives it only
// the days before it.
func forecastCurveDay(data curveData, day int) (float64, error) {
	history := data.values[max(0, day-curveHistoryDays):day]
	raw, err := forecast.Handle(forecast.ToolForecastSeries, map[string]any{
		"values": history, "horizon": 1, "model": "auto", "backend": "auto",
	})
	if err != nil {
		return 0, err
	}
	point, _ := asMap(raw)["point"].([]float64)
	if len(point) != 1 || math.IsNaN(point[0]) || math.IsInf(point[0], 0) {
		return 0, fmt.Errorf("the forecasting engine returned no forecast for %s", data.at(day).Format("2006-01-02"))
	}
	return point[0], nil
}

// mutateCurve returns a copy in which every day from the given one on has a
// different value.
func mutateCurve(data curveData, from int, seed int64) curveData {
	rng := rand.New(rand.NewSource(seed))
	level := curveMean(data.values) + 1
	values := append([]float64{}, data.values...)
	for i := from; i < len(values); i++ {
		values[i] = values[i]*(2+rng.Float64()) + level
	}
	data.values = values
	return data
}
