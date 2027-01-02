package model

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// Tool permissions narrow what one agent may use among the tools its domain has.
// None of them lets an agent act, decide, or change a policy.
const (
	// PermissionRead allows tools that read the case or calculate.
	PermissionRead = "read"
	// PermissionScript allows sandboxed scripts.
	PermissionScript = "script"
	// PermissionWeb allows web search.
	PermissionWeb = "web"
)

// SpecialistLimits are one agent's own limits. A zero uses the team's limit. The
// team's totals for tokens, money, and time hold whatever an agent is allowed.
type SpecialistLimits struct {
	MaxTurns           int     `json:"max_turns,omitempty" yaml:"max_turns"`
	MaxTokens          int     `json:"max_tokens,omitempty" yaml:"max_tokens"`
	MaxCostUSD         float64 `json:"max_cost_usd,omitempty" yaml:"max_cost_usd"`
	MaxWallTimeSeconds float64 `json:"max_wall_time_seconds,omitempty" yaml:"max_wall_time_seconds"`
}

// Reached names the limit that this much use has reached, or returns nothing.
// Turns are counted by the caller, which has to plan for the last one.
func (l *SpecialistLimits) Reached(tokens int, costUSD, seconds float64) string {
	switch {
	case l == nil:
		return ""
	case l.MaxTokens > 0 && tokens >= l.MaxTokens:
		return "agent_max_tokens"
	case l.MaxCostUSD > 0 && costUSD >= l.MaxCostUSD:
		return "agent_max_cost_usd"
	case l.MaxWallTimeSeconds > 0 && seconds >= l.MaxWallTimeSeconds:
		return "agent_max_wall_time"
	}
	return ""
}

// Turns is how many turns the agent gets when its team allows this many.
func (l *SpecialistLimits) Turns(team int) int {
	if l != nil && l.MaxTurns > 0 {
		return l.MaxTurns
	}
	return team
}

// toolPermission is the permission a tool needs.
func toolPermission(tool string) string {
	switch tool {
	case "run_script", "code_mode":
		return PermissionScript
	case "web_search":
		return PermissionWeb
	}
	return PermissionRead
}

// MayUse reports whether the agent's permissions cover a tool. An agent that
// declares none is limited only by its list of tools.
func (s SpecialistTemplate) MayUse(tool string) bool {
	return len(s.Permissions) == 0 || slices.Contains(s.Permissions, toolPermission(tool))
}

// CheckSpecialist refuses permissions that do not exist and limits below zero.
func CheckSpecialist(spec SpecialistTemplate) error {
	for _, name := range spec.Permissions {
		switch name {
		case PermissionRead, PermissionScript, PermissionWeb:
		default:
			return fmt.Errorf("agent permission %q is not allowed; use read, script, or web", name)
		}
	}
	for _, tool := range spec.Tools {
		if !spec.MayUse(tool) {
			return fmt.Errorf("tool %q needs the %q permission, which the agent does not declare", tool, toolPermission(tool))
		}
	}
	if l := spec.Limits; l != nil && (l.MaxTurns < 0 || l.MaxTokens < 0 || !validAmount(l.MaxCostUSD) || !validAmount(l.MaxWallTimeSeconds)) {
		return fmt.Errorf("agent limits must be zero or positive")
	}
	return nil
}

func validAmount(v float64) bool { return v >= 0 && !math.IsInf(v, 0) }

// ModelTiers are the model roles an agent can be given. Each one is a model the
// operator configured, so a tier can never name another model.
var ModelTiers = []string{"worker", "steward", "judge", "arbiter", "verifier", "critic"}

// defaultModelTiers leave out the roles that check other agents' work.
var defaultModelTiers = []string{"worker", "steward", "arbiter", "critic"}

// Tiers are the model tiers agents of this team may use.
func (p SpecialistPolicy) Tiers() []string {
	if len(p.AllowedModelTiers) > 0 {
		return p.AllowedModelTiers
	}
	return defaultModelTiers
}

// CheckModelTier returns the tier in the form it is stored, or an error when this
// team may not use it. An empty tier means the worker model.
func (p SpecialistPolicy) CheckModelTier(tier string) (string, error) {
	tier = strings.ToLower(strings.TrimSpace(tier))
	if tier == "" || slices.Contains(p.Tiers(), tier) {
		return tier, nil
	}
	return "", fmt.Errorf("model tier %q is not allowed; use one of %s", tier, strings.Join(p.Tiers(), ", "))
}
