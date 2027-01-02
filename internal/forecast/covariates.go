package forecast

import "fmt"

// covariates are numbers known for each past period and planned for each future
// one, such as a promotion. names, past, and future share their order.
type covariates struct {
	names        []string
	past, future [][]float64
}

// parseCovariates reads covariates and future_covariates. keep applies the
// same cutoff as the series.
func parseCovariates(args map[string]any, n, horizon int, keep func([]float64) ([]float64, error)) (*covariates, error) {
	raw, ok := args["covariates"].(map[string]any)
	if args["covariates"] != nil && !ok {
		return nil, fmt.Errorf("covariates must hold one list of numbers per name")
	}
	planned, ok := args["future_covariates"].(map[string]any)
	if args["future_covariates"] != nil && !ok {
		return nil, fmt.Errorf("future_covariates must hold one list of numbers per name")
	}
	for name := range planned {
		if raw[name] == nil {
			return nil, fmt.Errorf("future_covariates has %s, and covariates does not, so its effect is unknown", name)
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 32 {
		return nil, fmt.Errorf("at most 32 covariates are accepted")
	}
	out := &covariates{names: sortedKeys(raw)}
	for _, name := range out.names {
		past, _, err := ParseSeries(raw[name])
		if err != nil {
			return nil, fmt.Errorf("covariate %s cannot be read: %w", name, err)
		}
		if len(past) != n {
			return nil, fmt.Errorf("covariate %s has %d values and the series has %d; planned values go in future_covariates", name, len(past), n)
		}
		if past, err = keep(past); err != nil {
			return nil, err
		}
		future, _, err := ParseSeries(planned[name])
		if err != nil {
			return nil, fmt.Errorf("future_covariates needs the planned values of %s: %w", name, err)
		}
		if len(future) < horizon {
			return nil, fmt.Errorf("future_covariates has %d values of %s and the horizon is %d", len(future), name, horizon)
		}
		out.past = append(out.past, past)
		out.future = append(out.future, future[:horizon])
	}
	return out, nil
}

// effect is what the covariates add to a series: one number per past period up
// to end, and one per later period. Trend and season are fitted beside them, so
// a promotion that always falls in December is not given all of December.
func (c *covariates) effect(history []float64, end, horizon, period int) (past, next []float64) {
	season := 0
	if period >= 2 && end >= 2*period {
		season = period
	}
	x := make([][]float64, end)
	for i := range x {
		row := make([]float64, len(c.names)+1+season)
		for j := range c.names {
			row[j] = c.past[j][i]
		}
		row[len(c.names)] = float64(i)
		if season > 0 {
			row[len(c.names)+1+i%season] = 1
		}
		x[i] = row
	}
	fit := fitRidge(x, history[:end], 0.1)
	add := func(at int) float64 {
		sum := 0.0
		for j := range c.names {
			if at < len(c.past[j]) {
				sum += fit.coef[j] * c.past[j][at]
			} else {
				sum += fit.coef[j] * c.future[j][at-len(c.past[j])]
			}
		}
		return sum
	}
	past, next = make([]float64, end), make([]float64, horizon)
	for i := range past {
		past[i] = add(i)
	}
	for h := range next {
		next[h] = add(end + h)
	}
	return past, next
}

func subtract(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] - b[i]
	}
	return out
}

func addSeries(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] + b[i]
	}
	return out
}
