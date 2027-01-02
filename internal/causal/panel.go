package causal

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// number reads a measured value. Text is accepted when all of it is a number.
func number(v any) (float64, bool) {
	var out float64
	switch n := v.(type) {
	case float64:
		out = n
	case float32:
		out = float64(n)
	case int:
		out = float64(n)
	case int64:
		out = float64(n)
	case bool:
		if n {
			out = 1
		}
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return 0, false
		}
		out = f
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		out = f
	default:
		return 0, false
	}
	return out, !math.IsNaN(out) && !math.IsInf(out, 0)
}

func text(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(n)
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(n))
	}
}

// Earlier orders periods: numbers by value, and everything else as text, which is
// right for ISO dates.
func Earlier(a, b string) bool {
	x, errX := strconv.ParseFloat(a, 64)
	y, errY := strconv.ParseFloat(b, 64)
	if errX == nil && errY == nil {
		return x < y
	}
	return a < b
}

// periodsOf sorts the periods, and refuses names that do not sort in time order.
func periodsOf(seen map[string]bool) ([]string, error) {
	out := make([]string, 0, len(seen))
	numbers, dates := 0, 0
	for p := range seen {
		out = append(out, p)
		if _, err := strconv.ParseFloat(p, 64); err == nil {
			numbers++
		} else if isoLike(p) {
			dates++
		}
	}
	if numbers != len(out) && dates != len(out) {
		return nil, fmt.Errorf("periods must all be numbers or ISO dates such as 2026-03-31, so that their order is certain")
	}
	sort.Slice(out, func(i, j int) bool { return Earlier(out[i], out[j]) })
	return out, nil
}

// isoLike accepts 2026-03, 2026-03-31, 2026-W05, and timestamps.
func isoLike(p string) bool {
	if len(p) == 8 && p[4:6] == "-W" {
		_, a := strconv.Atoi(p[:4])
		_, b := strconv.Atoi(p[6:])
		return a == nil && b == nil
	}
	for _, layout := range []string{"2006-01-02", "2006-01", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, p); err == nil {
			return true
		}
	}
	return false
}

// panel holds the mean outcome of each unit in each period. A missing cell is NaN.
type panel struct {
	units   []string
	periods []string
	value   [][]float64
	region  []string
	skipped int
}

const maxPanelCells = 2_000_000

func readPanel(rows []map[string]any, outcome, unit, when, region string) (panel, error) {
	if outcome == "" || unit == "" || when == "" {
		return panel{}, fmt.Errorf("outcome, unit, and time are required")
	}
	type cell struct {
		sum float64
		n   int
	}
	var out panel
	cells, seen, regions := map[string]map[string]*cell{}, map[string]bool{}, map[string]string{}
	for _, row := range rows {
		y, ok := number(row[outcome])
		u, t := text(row[unit]), text(row[when])
		if !ok || u == "" || t == "" {
			out.skipped++
			continue
		}
		if region != "" {
			r := text(row[region])
			if old, known := regions[u]; r == "" || (known && old != r) {
				return panel{}, fmt.Errorf("%s has no single %s", u, region)
			}
			regions[u] = r
		}
		if cells[u] == nil {
			cells[u] = map[string]*cell{}
			out.units = append(out.units, u)
		}
		c := cells[u][t]
		if c == nil {
			c = &cell{}
			cells[u][t] = c
		}
		c.sum, c.n = c.sum+y, c.n+1
		seen[t] = true
	}
	var err error
	if out.periods, err = periodsOf(seen); err != nil {
		return panel{}, err
	}
	if len(out.units)*len(out.periods) > maxPanelCells {
		return panel{}, fmt.Errorf("%d units over %d periods are too many", len(out.units), len(out.periods))
	}
	sort.Strings(out.units)
	for _, u := range out.units {
		line := make([]float64, len(out.periods))
		for j, t := range out.periods {
			line[j] = math.NaN()
			if c := cells[u][t]; c != nil {
				line[j] = c.sum / float64(c.n)
			}
		}
		out.value = append(out.value, line)
		out.region = append(out.region, regions[u])
	}
	return out, nil
}

// complete leaves out units with a missing period, and names them.
func (p panel) complete() (panel, []string) {
	out := p
	out.units, out.value, out.region = nil, nil, nil
	var left []string
	for i, u := range p.units {
		whole := true
		for _, v := range p.value[i] {
			whole = whole && !math.IsNaN(v)
		}
		if !whole {
			left = append(left, u)
			continue
		}
		out.units, out.value, out.region = append(out.units, u), append(out.value, p.value[i]), append(out.region, p.region[i])
	}
	return out, left
}

// variance is the sample variance, which needs two values.
func variance(v []float64) float64 {
	if len(v) < 2 {
		return math.NaN()
	}
	m, sum := mean(v), 0.0
	for _, x := range v {
		sum += (x - m) * (x - m)
	}
	return sum / float64(len(v)-1)
}
