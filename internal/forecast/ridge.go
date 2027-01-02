package forecast

import "math"

// ridgeModel is a linear model. coef applies to the raw feature values.
type ridgeModel struct {
	coef, scale []float64
	intercept   float64
}

// fitRidge shrinks the coefficients of standardized features, so the unit of a
// feature does not decide how much it is shrunk. The intercept is not shrunk.
func fitRidge(x [][]float64, y []float64, lambda float64) ridgeModel {
	p, n := len(x[0]), float64(len(x))
	center, scale := make([]float64, p), make([]float64, p)
	for _, row := range x {
		for j, v := range row {
			center[j] += v / n
		}
	}
	for _, row := range x {
		for j, v := range row {
			scale[j] += (v - center[j]) * (v - center[j]) / n
		}
	}
	for j := range scale {
		scale[j] = math.Sqrt(scale[j])
		if scale[j] <= 1e-9*math.Abs(center[j]) {
			scale[j] = 0 // constant, so it cannot explain anything
		}
	}
	middle := mean(y)
	xtx, xty := make([][]float64, p), make([]float64, p)
	for i := range xtx {
		xtx[i] = make([]float64, p)
		xtx[i][i] = lambda
	}
	z := make([]float64, p)
	for r, row := range x {
		for j, v := range row {
			z[j] = 0
			if scale[j] > 0 {
				z[j] = (v - center[j]) / scale[j]
			}
		}
		for i := range z {
			xty[i] += z[i] * (y[r] - middle)
			for j := range z {
				xtx[i][j] += z[i] * z[j]
			}
		}
	}
	m := ridgeModel{coef: solveLinear(xtx, xty), scale: scale, intercept: middle}
	for j := range m.coef {
		if scale[j] == 0 {
			m.coef[j] = 0
			continue
		}
		m.coef[j] /= scale[j]
		m.intercept -= m.coef[j] * center[j]
	}
	return m
}

func (m ridgeModel) predict(x []float64) float64 {
	out := m.intercept
	for j, v := range x {
		out += m.coef[j] * v
	}
	return out
}
