// Package worklimit holds the limits that every pattern and causal tool shares,
// and the estimates of how much work each one does. An operator can raise the
// limits for large panels. Input over a limit is refused and never cut short.
package worklimit

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// The environment variables that replace the defaults.
const (
	PointsEnv     = "AGENT_FACTORY_PATTERN_MAX_POINTS"
	RecordsEnv    = "AGENT_FACTORY_PATTERN_MAX_RECORDS"
	OutputRowsEnv = "AGENT_FACTORY_PATTERN_MAX_OUTPUT_ROWS"
	OperationsEnv = "AGENT_FACTORY_PATTERN_MAX_OPERATIONS"
)

const (
	DefaultPoints     = 4096
	DefaultRecords    = 100_000
	DefaultOutputRows = 64
	// DefaultOperations stops one tool call after some tens of seconds of work.
	DefaultOperations = 4_000_000_000
)

// Limits bound one pattern tool call.
type Limits struct {
	// Points is the longest series a tool accepts.
	Points int
	// Records is the most rows a tool accepts.
	Records int
	// OutputRows is the most ranked rows a tool returns. It says when there were more.
	OutputRows int
	// Operations is the most work one call may do. Work can grow with the square
	// of the input, so a higher limit on points alone is not enough to bound it.
	Operations int
}

// Load returns the limits in force. A value that is not a whole number above zero
// is an error, because falling back to a default would hide it.
func Load() (Limits, error) {
	out := Limits{Points: DefaultPoints, Records: DefaultRecords, OutputRows: DefaultOutputRows, Operations: DefaultOperations}
	for _, item := range []struct {
		env string
		to  *int
	}{{PointsEnv, &out.Points}, {RecordsEnv, &out.Records}, {OutputRowsEnv, &out.OutputRows}, {OperationsEnv, &out.Operations}} {
		raw := strings.TrimSpace(os.Getenv(item.env))
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Limits{}, fmt.Errorf("%s must be a whole number greater than zero", item.env)
		}
		*item.to = n
	}
	return out, nil
}

// CheckPoints refuses a series that is too long.
func (l Limits) CheckPoints(n int) error {
	if n > l.Points {
		return fmt.Errorf("series longer than %d points; raise %s to allow it", l.Points, PointsEnv)
	}
	return nil
}

// CheckRecords refuses a table with too many rows.
func (l Limits) CheckRecords(tool string, n int) error {
	if n > l.Records {
		return fmt.Errorf("%s refuses more than %d records; raise %s to allow it", tool, l.Records, RecordsEnv)
	}
	return nil
}

// CheckOperations refuses work that would take too long. Go code cannot be stopped
// part of the way, so the check comes first.
func (l Limits) CheckOperations(tool string, ops int) error {
	if ops > l.Operations {
		return fmt.Errorf("%s would need about %d operations and the limit is %d; use fewer points or raise %s", tool, ops, l.Operations, OperationsEnv)
	}
	return nil
}

// ChangepointOps is the work of scoring n points for anomalies or change points. The
// search is pruned, but a quiet series keeps most candidates, so it can grow with
// the square of n. Those comparisons are cheap and count as a quarter each.
func ChangepointOps(n int) int {
	return max(product(n, 512), product(n, n)/8)
}

// SubsequenceOps is the work of comparing every pair of windows.
func SubsequenceOps(n, window int) int {
	if window < 4 {
		window = 8
	}
	window = min(window, max(4, n/2))
	return product(product(n, n)/2, window)
}

// LocalizeOps is the work of grouping n records by every set of one, two, or three
// of the dimensions.
func LocalizeOps(n, dimensions int) int {
	d := dimensions
	return product(n, 64*(d+d*(d-1)/2+d*(d-1)*(d-2)/6))
}

// CausalGraphOps is the work of testing every lagged pair of series.
func CausalGraphOps(n, series, maxLag int) int {
	v := series
	return product(product(maxLag*maxLag, v*v), n+v*v*v)
}

// CausalEffectOps is the work of one effect estimate and its refutations.
func CausalEffectOps(n, controls int) int {
	return product(n, 1024+64*(controls+1)*(controls+1))
}

// product multiplies two counts and stays at the largest int instead of wrapping.
func product(a, b int) int {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > math.MaxInt/b {
		return math.MaxInt
	}
	return a * b
}
