package forecast

import "math"

// DemandClass is the Syntetos-Boylan pattern.
type DemandClass struct {
	Class string  `json:"class"` // smooth, erratic, intermittent, lumpy
	ADI   float64 `json:"adi"`
	CV2   float64 `json:"cv2"`
	N     int     `json:"n"`
	Zeros int     `json:"zeros"`
}

// ClassifyDemand uses ADI and CV^2 thresholds 1.32 and 0.49.
func ClassifyDemand(values []float64) DemandClass {
	n := len(values)
	if n == 0 {
		return DemandClass{Class: "smooth"}
	}
	zeros := 0
	var nz []float64
	last := -1
	intervals := 0
	gapSum := 0
	for i, v := range values {
		if v == 0 {
			zeros++
			continue
		}
		nz = append(nz, v)
		if last >= 0 {
			gapSum += i - last
			intervals++
		}
		last = i
	}
	adi := float64(n)
	if intervals > 0 {
		adi = float64(gapSum) / float64(intervals)
	} else if len(nz) > 0 {
		adi = float64(n) / float64(len(nz))
	}
	cv2 := 0.0
	if len(nz) > 0 {
		m := mean(nz)
		if m != 0 {
			cv2 = variance(nz) / (m * m)
		}
	}
	class := "smooth"
	switch {
	case adi >= 1.32 && cv2 >= 0.49:
		class = "lumpy"
	case adi >= 1.32:
		class = "intermittent"
	case cv2 >= 0.49:
		class = "erratic"
	}
	return DemandClass{Class: class, ADI: adi, CV2: cv2, N: n, Zeros: zeros}
}

// Croston forecasts intermittent demand with optional SBA bias correction.
func Croston(history []float64, horizon int, alpha float64, sba bool) []float64 {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	z, p := 0.0, 1.0
	q := 1
	started := false
	for _, v := range history {
		if v != 0 {
			if !started {
				z, p, started = v, float64(q), true
			} else {
				z = z + alpha*(v-z)
				p = p + alpha*(float64(q)-p)
			}
			q = 1
		} else {
			q++
		}
	}
	if !started {
		return make([]float64, horizon)
	}
	if p < 1 {
		p = 1
	}
	rate := z / p
	if sba {
		rate *= (1 - alpha/2)
	}
	out := make([]float64, horizon)
	for i := range out {
		out[i] = rate
	}
	return out
}

// TSB is Teunter-Syntetos-Babai intermittent forecasting.
func TSB(history []float64, horizon int, alpha, beta float64) []float64 {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.1
	}
	if beta <= 0 || beta >= 1 {
		beta = 0.05
	}
	z, prob := 0.0, 0.0
	started := false
	for _, v := range history {
		occ := 0.0
		if v != 0 {
			occ = 1
			if !started {
				z, started = v, true
			} else {
				z = z + alpha*(v-z)
			}
		}
		prob = prob + beta*(occ-prob)
	}
	rate := z * prob
	out := make([]float64, horizon)
	for i := range out {
		out[i] = rate
	}
	return out
}

// StockoutWindow is a zero-sales, zero-inventory span.
type StockoutWindow struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ImputeStockouts flags zero-sales with zero inventory and imputes demand from
// nearby in-stock periods. Censored points are never treated as true zeros.
func ImputeStockouts(sales, inventory []float64) (imputed []float64, windows []StockoutWindow, flags []bool) {
	n := len(sales)
	imputed = copyFloats(sales)
	flags = make([]bool, n)
	if len(inventory) != n {
		return imputed, nil, flags
	}
	inWindow := false
	start := 0
	for i := 0; i < n; i++ {
		censored := sales[i] == 0 && inventory[i] <= 0
		flags[i] = censored
		if censored && !inWindow {
			inWindow = true
			start = i
		}
		if inWindow && (!censored || i == n-1) {
			end := i - 1
			if censored && i == n-1 {
				end = i
			}
			if end >= start {
				windows = append(windows, StockoutWindow{Start: start, End: end})
				fill := neighborDemand(sales, flags, start, end)
				for j := start; j <= end; j++ {
					imputed[j] = fill
				}
			}
			inWindow = false
		}
	}
	return imputed, windows, flags
}

func neighborDemand(sales []float64, censored []bool, start, end int) float64 {
	var vals []float64
	for i := start - 1; i >= 0 && len(vals) < 4; i-- {
		if i < len(censored) && censored[i] {
			continue
		}
		vals = append(vals, sales[i])
	}
	for i := end + 1; i < len(sales) && len(vals) < 8; i++ {
		if i < len(censored) && censored[i] {
			continue
		}
		vals = append(vals, sales[i])
	}
	if len(vals) == 0 {
		return 0
	}
	return math.Max(0, mean(vals))
}
