package steward

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// TeamLimitsEnv is the factory-wide setting for the limits of steward-built teams,
// such as "agents=6,turns=10,tokens=300000". A build can override each one.
const TeamLimitsEnv = "AGENT_FACTORY_TEAM_LIMITS"

const (
	defaultTeamRounds  = 2
	defaultTeamCostUSD = 2.0
	defaultTeamTokens  = 60000
	defaultTeamSeconds = 180
	// maxAgentTurns is the most turns a design may give one agent when the owner
	// set no limit on turns.
	maxAgentTurns = 12
)

// TeamLimits are what the owner allows a steward-built team. A zero keeps the
// default, which grows with the length of the cases and with the work the steward
// plans. A value that is set is a hard limit and the steward cannot pass it.
type TeamLimits struct {
	// Designs is how many designs the steward may try.
	Designs int `json:"designs,omitempty"`
	// Agents is the most agents on a team.
	Agents int `json:"agents,omitempty"`
	// Rounds above 1 let the coordinator add agents during a case.
	Rounds int `json:"rounds,omitempty"`
	// Replies is how often agents may answer each other on one case.
	Replies int `json:"replies,omitempty"`
	// Turns is the most turns one agent takes on a case.
	Turns int `json:"turns,omitempty"`
	// Tokens, CostUSD, and Seconds are for the whole team on one case.
	Tokens  int     `json:"tokens,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// ModelTiers are the model roles agents may use.
	ModelTiers []string `json:"model_tiers,omitempty"`
}

// fields lists every number with its name in text and its ceiling. The
// ceilings keep a typing error from starting a run that never ends.
func (l *TeamLimits) fields() []struct {
	name    string
	whole   *int
	amount  *float64
	ceiling float64
} {
	return []struct {
		name    string
		whole   *int
		amount  *float64
		ceiling float64
	}{
		{"designs", &l.Designs, nil, 20}, {"agents", &l.Agents, nil, 32}, {"rounds", &l.Rounds, nil, 10}, {"replies", &l.Replies, nil, 10},
		{"turns", &l.Turns, nil, 50}, {"tokens", &l.Tokens, nil, maxCaseTokens}, {"cost_usd", nil, &l.CostUSD, 1000}, {"seconds", nil, &l.Seconds, maxCaseSeconds},
	}
}

// Check refuses a limit below zero or above its ceiling, and a model tier that
// does not exist.
func (l TeamLimits) Check() error {
	for _, f := range l.fields() {
		value := 0.0
		if f.whole != nil {
			value = float64(*f.whole)
		} else {
			value = *f.amount
		}
		if !(value >= 0 && value <= f.ceiling) {
			return fmt.Errorf("team limit %s must be between 0 and %v", f.name, int(f.ceiling))
		}
	}
	for _, tier := range l.ModelTiers {
		if !slices.Contains(model.ModelTiers, tier) {
			return fmt.Errorf("model tier %q is not known; use %s", tier, strings.Join(model.ModelTiers, ", "))
		}
	}
	return nil
}

// ParseTeamLimits reads limits written as "agents=6,turns=10,model_tiers=worker|steward".
func ParseTeamLimits(text string) (TeamLimits, error) {
	var out TeamLimits
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		name, raw, _ := strings.Cut(part, "=")
		name, raw = strings.TrimSpace(name), strings.TrimSpace(raw)
		if name == "model_tiers" {
			for _, tier := range strings.Split(raw, "|") {
				out.ModelTiers = append(out.ModelTiers, strings.ToLower(strings.TrimSpace(tier)))
			}
			continue
		}
		known := false
		for _, f := range out.fields() {
			if f.name != name {
				continue
			}
			known = true
			var err error
			if f.whole != nil {
				*f.whole, err = strconv.Atoi(raw)
			} else {
				*f.amount, err = strconv.ParseFloat(raw, 64)
			}
			if err != nil {
				return TeamLimits{}, fmt.Errorf("team limit %s=%q is not a number", name, raw)
			}
		}
		if !known {
			return TeamLimits{}, fmt.Errorf("unknown team limit %q", name)
		}
	}
	return out, out.Check()
}

// withDefaults fills the limits a build leaves open from the factory's setting.
func (l TeamLimits) withDefaults() (TeamLimits, error) {
	if err := l.Check(); err != nil {
		return l, err
	}
	factory, err := ParseTeamLimits(os.Getenv(TeamLimitsEnv))
	if err != nil {
		return l, fmt.Errorf("%s: %w", TeamLimitsEnv, err)
	}
	from := factory.fields()
	for i, f := range l.fields() {
		if f.whole != nil && *f.whole == 0 {
			*f.whole = *from[i].whole
		}
		if f.amount != nil && *f.amount == 0 {
			*f.amount = *from[i].amount
		}
	}
	if len(l.ModelTiers) == 0 {
		l.ModelTiers = factory.ModelTiers
	}
	return l, nil
}

// MaxReplies is how often agents may answer each other on one case.
func (l TeamLimits) MaxReplies() int { return orInt(l.Replies, teamReplies) }

// StartingPolicy is the team's policy before the cases and the design are known.
func (l TeamLimits) StartingPolicy(agents int) model.SpecialistPolicy {
	return model.SpecialistPolicy{
		MaxSpecialists: agents, MaxTotalTokens: defaultTeamTokens, MaxCostUSD: orFloat(l.CostUSD, defaultTeamCostUSD),
		MaxWallTimeSeconds: defaultTeamSeconds, MaxTurnsPerSpecialist: l.Turns, MaxRounds: orInt(l.Rounds, defaultTeamRounds),
		AllowedModelTiers: slices.Clone(l.ModelTiers),
	}
}

// ForInvestigation gives the owner's limits on turns and time to each agent that
// has none of its own. The agents of an investigation work one after another, and
// no team policy counts their turns.
func (l TeamLimits) ForInvestigation(agents []model.SpecialistTemplate) []model.SpecialistTemplate {
	if l.Turns == 0 && l.Seconds == 0 {
		return agents
	}
	out := slices.Clone(agents)
	for i := range out {
		var own model.SpecialistLimits
		if out[i].Limits != nil {
			own = *out[i].Limits
		}
		own.MaxTurns, own.MaxWallTimeSeconds = orInt(own.MaxTurns, l.Turns), orFloat(own.MaxWallTimeSeconds, l.Seconds)
		out[i].Limits = &own
	}
	return out
}

// Fit makes room for what the steward planned for its agents, and then applies
// the limits the owner set. Money is never raised here: only the owner does that.
func (l TeamLimits) Fit(policy *model.SpecialistPolicy, agents []model.SpecialistTemplate) {
	tokens, together, inOrder, ordered := 0, 0.0, 0.0, false
	for _, agent := range agents {
		ordered = ordered || len(agent.After) > 0
		if agent.Limits == nil {
			continue
		}
		tokens += agent.Limits.MaxTokens
		together = max(together, agent.Limits.MaxWallTimeSeconds)
		inOrder += agent.Limits.MaxWallTimeSeconds
	}
	if ordered {
		together = inOrder
	}
	policy.MaxTotalTokens = max(policy.MaxTotalTokens, min(tokens, maxCaseTokens))
	policy.MaxWallTimeSeconds = max(policy.MaxWallTimeSeconds, min(together, maxCaseSeconds))
	policy.MaxTotalTokens = orInt(l.Tokens, policy.MaxTotalTokens)
	policy.MaxWallTimeSeconds = orFloat(l.Seconds, policy.MaxWallTimeSeconds)
}

// agentCeiling is the most one agent's own limits may be.
func (l TeamLimits) agentCeiling() model.SpecialistLimits {
	return model.SpecialistLimits{
		MaxTurns: orInt(l.Turns, maxAgentTurns), MaxTokens: orInt(l.Tokens, maxCaseTokens),
		MaxCostUSD: orFloat(l.CostUSD, defaultTeamCostUSD), MaxWallTimeSeconds: orFloat(l.Seconds, maxCaseSeconds),
	}
}

// holdAgents applies the owner's policy to the agents of a draft. A model tier the
// team may not use refuses the draft. A limit that is too high is lowered, and the
// draft's assumptions say so.
func (l TeamLimits) holdAgents(draft *Draft) error {
	policy, ceiling := model.SpecialistPolicy{AllowedModelTiers: l.ModelTiers}, l.agentCeiling()
	for i := range draft.Agents {
		agent := &draft.Agents[i]
		tier, err := policy.CheckModelTier(agent.ModelTier)
		if err != nil {
			return fmt.Errorf("agent %s: %w", agent.ID, err)
		}
		agent.ModelTier = tier
		if agent.Limits == nil {
			continue
		}
		own, lowered := *agent.Limits, []string{}
		if own.MaxTurns > ceiling.MaxTurns {
			own.MaxTurns = ceiling.MaxTurns
			lowered = append(lowered, fmt.Sprintf("%d turns", own.MaxTurns))
		}
		if own.MaxTokens > ceiling.MaxTokens {
			own.MaxTokens = ceiling.MaxTokens
			lowered = append(lowered, fmt.Sprintf("%d tokens", own.MaxTokens))
		}
		if own.MaxCostUSD > ceiling.MaxCostUSD {
			own.MaxCostUSD = ceiling.MaxCostUSD
			lowered = append(lowered, fmt.Sprintf("$%.2f", own.MaxCostUSD))
		}
		if own.MaxWallTimeSeconds > ceiling.MaxWallTimeSeconds {
			own.MaxWallTimeSeconds = ceiling.MaxWallTimeSeconds
			lowered = append(lowered, fmt.Sprintf("%.0f seconds", own.MaxWallTimeSeconds))
		}
		agent.Limits = &own
		if len(lowered) > 0 {
			draft.Assumptions = append(draft.Assumptions, fmt.Sprintf("Agent %s asked for more than this team allows and gets %s.", agent.ID, strings.Join(lowered, ", ")))
		}
	}
	return nil
}

func orInt(v, fallback int) int {
	if v > 0 {
		return v
	}
	return fallback
}

func orFloat(v, fallback float64) float64 {
	if v > 0 {
		return v
	}
	return fallback
}
