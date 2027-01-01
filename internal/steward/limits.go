package steward

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// DefaultLimitUSD is the spending limit a build uses when none is given.
	DefaultLimitUSD = 25.0
	// DefaultTokens is the token cap a build uses when none is given.
	DefaultTokens = 3_000_000
)

// DefaultBuildLimitEnv is the factory-wide spending limit for a goal build
// that does not set one. $25 is used when it is unset.
const DefaultBuildLimitEnv = "AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD"

// DefaultBuildLimitUSD is the spending limit a build uses when none is given.
// An unset environment variable keeps the built-in $25 fallback.
func DefaultBuildLimitUSD() (float64, error) {
	raw := strings.TrimSpace(os.Getenv(DefaultBuildLimitEnv))
	if raw == "" {
		return DefaultLimitUSD, nil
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
	return limit > 0 && limit < model.NoLimitUSD
}

// DefaultBuildTokensEnv is the factory-wide token cap for a goal build that
// does not set one. 3,000,000 is used when it is unset.
const DefaultBuildTokensEnv = "AGENT_FACTORY_DEFAULT_BUILD_TOKENS"

// DefaultBuildTokens is the token cap a build uses when none is given and the
// spending limit is at the factory default. An unset environment variable
// keeps the built-in 3,000,000 fallback.
func DefaultBuildTokens() (int, error) {
	raw := strings.TrimSpace(os.Getenv(DefaultBuildTokensEnv))
	if raw == "" {
		return DefaultTokens, nil
	}
	tokens, err := strconv.Atoi(raw)
	if err != nil || tokens <= 0 {
		return 0, fmt.Errorf("%s must be a token limit greater than zero", DefaultBuildTokensEnv)
	}
	return tokens, nil
}

// CheckBuildTokenLimit refuses a token cap a person set that is not greater than zero.
func CheckBuildTokenLimit(tokens int) error {
	if tokens <= 0 {
		return fmt.Errorf("a token limit must be greater than zero")
	}
	return nil
}

// scaleBuildTokens raises the default token cap in proportion to a spending
// limit above the factory default, so a larger budget can still be spent on design.
func scaleBuildTokens(base int, spending, factoryLimit float64) int {
	if base <= 0 {
		base = DefaultTokens
	}
	if factoryLimit <= 0 || spending <= factoryLimit {
		return base
	}
	scaled := math.Round(float64(base) * (spending / factoryLimit))
	if scaled >= float64(math.MaxInt) {
		return math.MaxInt
	}
	n := int(scaled)
	if n < base {
		return base
	}
	return n
}
