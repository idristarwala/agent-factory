package engine

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// DefaultBuildLimitEnv is the factory-wide spending limit for a goal build
// that does not set one. $25 is used when it is unset.
const DefaultBuildLimitEnv = "AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD"

// DefaultBuildLimitUSD is the spending limit a build uses when none is given.
// An unset environment variable keeps the built-in $25 fallback.
func DefaultBuildLimitUSD() (float64, error) {
	raw := strings.TrimSpace(os.Getenv(DefaultBuildLimitEnv))
	if raw == "" {
		return defaultBuildLimitUSD, nil
	}
	limit, err := strconv.ParseFloat(raw, 64)
	if err != nil || !validBuildLimit(limit) {
		return 0, fmt.Errorf("%s must be a spending limit greater than zero", DefaultBuildLimitEnv)
	}
	return limit, nil
}

// CheckBuildSpendingLimit refuses a limit a person set that is not greater than zero.
func CheckBuildSpendingLimit(limit float64) error {
	if !validBuildLimit(limit) {
		return fmt.Errorf("a spending limit must be greater than zero")
	}
	return nil
}

func validBuildLimit(limit float64) bool {
	return !math.IsNaN(limit) && !math.IsInf(limit, 0) && limit > 0
}
