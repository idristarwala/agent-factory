package timeseries

import (
	"math"

	"github.com/idristarwala/agent-factory/internal/changepoint"
)

// ChangePoint is one detected regime boundary. Index is the first point of the new regime.
type ChangePoint struct {
	Index  int     `json:"index"`
	Score  float64 `json:"score"`
	Kind   string  `json:"kind"`
	Method string  `json:"method"`
}

// PELT finds multiple offline change points by calling the shared changepoint package.
func PELT(values []float64, penalty float64, minSize int) []ChangePoint {
	if len(values) < 8 {
		return nil
	}
	if minSize < 2 {
		minSize = 2
	}
	got := changepoint.PELT(values, changepoint.Options{MinSize: minSize, Penalty: penalty, Cost: "l2"})
	return pointsFromIndexes(values, got.ChangePoints, minSize, "pelt", "mean_shift")
}

// BOCPD finds online change points by calling the shared changepoint package.
func BOCPD(values []float64, hazard float64, threshold float64) []ChangePoint {
	if len(values) < 8 {
		return nil
	}
	got := changepoint.BOCPD(values, changepoint.BOCPDOptions{Hazard: hazard, Threshold: threshold})
	seen := map[int]bool{}
	out := make([]ChangePoint, 0, len(got.ChangePoints))
	add := func(idx int) {
		if idx <= 0 || idx >= len(values) || seen[idx] {
			return
		}
		seen[idx] = true
		score := 0.0
		if idx < len(got.PChange) {
			score = got.PChange[idx]
		}
		out = append(out, ChangePoint{Index: idx, Score: round6(score), Kind: "run_length_reset", Method: "bocpd"})
	}
	for _, idx := range got.ChangePoints {
		add(idx)
	}
	// The shared detector reports a MAP run-length reset even when the
	// change posterior stays near the hazard. Use that reset as the online hit.
	for t := 1; t < len(got.RunLength); t++ {
		if got.RunLength[t] <= 2 && got.RunLength[t-1] >= 6 {
			add(t)
		}
	}
	return out
}

// DetectChangepoints runs PELT, BOCPD, or both and merges nearby hits.
func DetectChangepoints(values []float64, method string, penalty float64) []ChangePoint {
	switch method {
	case "bocpd":
		return BOCPD(values, 0, 0)
	case "pelt":
		return PELT(values, penalty, 4)
	default:
		pelt := PELT(values, penalty, 4)
		bocpd := BOCPD(values, 0, 0)
		return mergeChangepoints(pelt, bocpd, 3)
	}
}

func pointsFromIndexes(values []float64, indexes []int, minSize int, method, kind string) []ChangePoint {
	n := len(values)
	out := make([]ChangePoint, 0, len(indexes))
	for _, i := range indexes {
		if i <= 0 || i >= n {
			continue
		}
		left := Mean(values[max(0, i-minSize):i])
		rightEnd := i + minSize
		if rightEnd > n {
			rightEnd = n
		}
		right := Mean(values[i:rightEnd])
		out = append(out, ChangePoint{Index: i, Score: round6(math.Abs(right - left)), Kind: kind, Method: method})
	}
	return out
}

func mergeChangepoints(a, b []ChangePoint, tol int) []ChangePoint {
	all := append(append([]ChangePoint{}, a...), b...)
	if len(all) == 0 {
		return nil
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].Index < all[i].Index {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	out := []ChangePoint{all[0]}
	for _, cp := range all[1:] {
		last := &out[len(out)-1]
		if absInt(cp.Index-last.Index) <= tol {
			if cp.Score > last.Score {
				*last = cp
			}
			continue
		}
		out = append(out, cp)
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
