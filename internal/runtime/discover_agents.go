package runtime

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// toolDiscoverAgents has no dot, because model services refuse one in a name.
	toolDiscoverAgents = "collab_discover_agents"
	maxDiscovered      = 20
)

// discoverAgentsTool lets an agent look up others of its tenant. An agent gets it
// when its own tool list names it, or when the domain gives it to everybody.
func discoverAgentsTool(d model.Domain, named []string) []RegisteredTool {
	if !contains(named, toolDiscoverAgents) && (len(named) > 0 || !d.SwarmPolicy.PeerDiscovery) {
		return nil
	}
	text := func(about string) map[string]any { return map[string]any{"type": "string", "description": about} }
	return []RegisteredTool{builtinTool(toolDiscoverAgents, "Find other agents that can help: what they do, their tools, the messages they accept and where to reach them. Leave a field out to match every agent.", map[string]any{
		"type": "object", "properties": map[string]any{
			"capability": text("Words that describe what the agent must be able to do, such as a tool, a data source or a skill."),
			"domain_id":  text("Only agents of this domain."),
			"topic":      text("Only agents whose domain subscribes to this topic."),
			"role":       text("Only agents with this role."),
		},
	})}
}

func (r *Runner) discoverAgents(args map[string]any) (any, error) {
	word := func(name string) string { return strings.TrimSpace(asString(args[name])) }
	cards, err := r.host.DiscoverAgents(model.AgentQuery{Capability: word("capability"), DomainID: word("domain_id"), Topic: word("topic"), Role: word("role")})
	if err != nil {
		return nil, err
	}
	found := len(cards)
	if found > maxDiscovered {
		cards = cards[:maxDiscovered]
	}
	if cards == nil {
		cards = []model.AgentCard{}
	}
	return map[string]any{"agents": cards, "found": found}, nil
}
