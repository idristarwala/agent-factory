package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/streams"
)

const maxCardDescription = 240

// AgentCards returns the cards of every active agent of this factory's tenant. The
// domain definitions are the registry: a card is made from them on each call, so
// it changes together with its domain and cannot outlive it.
func (f *Factory) AgentCards() ([]model.AgentCard, error) {
	domains, err := f.ListDomains()
	if err != nil {
		return nil, err
	}
	var cards []model.AgentCard
	for _, d := range domains {
		if !d.Disabled {
			cards = append(cards, agentCards(f.currentTenant(), d)...)
		}
	}
	return cards, nil
}

// DiscoverAgents returns the cards that match every field of the query.
func (f *Factory) DiscoverAgents(q model.AgentQuery) ([]model.AgentCard, error) {
	cards, err := f.AgentCards()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(cards, func(card model.AgentCard) bool {
		return q.DomainID != "" && !strings.EqualFold(card.DomainID, q.DomainID) ||
			q.Role != "" && !strings.EqualFold(card.Role, q.Role) ||
			q.Topic != "" && !slices.Contains(card.SubscribedTopics, q.Topic) ||
			q.Capability != "" && !cardCan(card, q.Capability)
	}), nil
}

// cardCan reports whether every word of the capability is somewhere on the card.
func cardCan(card model.AgentCard, capability string) bool {
	about := strings.Join(slices.Concat(
		[]string{card.Role, card.Description}, card.Capabilities.Tags, card.Capabilities.Tools, card.Capabilities.DataScopes), " ")
	about = plainWords(about)
	for _, word := range strings.Fields(plainWords(capability)) {
		if !strings.Contains(about, word) {
			return false
		}
	}
	return true
}

func plainWords(text string) string {
	return strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(text))
}

// agentCards makes the cards of one domain: its specialists, or its single worker
// when it has none, and the roles that the factory plays for it.
func agentCards(tenant string, d model.Domain) []model.AgentCard {
	var cards []model.AgentCard
	add := func(card model.AgentCard) {
		if slices.ContainsFunc(cards, func(other model.AgentCard) bool { return other.AgentID == card.AgentID }) {
			return
		}
		card.TenantID, card.DomainID, card.GovernanceMode = tenant, d.ID, domainGovernanceMode(d)
		card.SubscribedTopics = append([]string{}, d.SwarmPolicy.Subscriptions...)
		card.Inbox = streams.InboxStreamID(d.ID, card.AgentID)
		if card.AuthorityCeiling == "" {
			card.AuthorityCeiling = model.CeilingPropose
		}
		card.Capabilities.Tags = known(card.Capabilities.Tags)
		card.Capabilities.Tools = known(card.Capabilities.Tools)
		card.Capabilities.DataScopes = known(sourceNames(d))
		cards = append(cards, card)
	}
	shared := append(append([]string{}, d.ReadOnlyTools...), d.PatternVocab.Tools...)
	if d.WebSearch.Enabled {
		shared = append(shared, toolWebSearch)
	}
	var tags []string
	for _, capability := range d.Capabilities {
		tags = append(tags, capability.ID)
	}
	asked := []string{streams.KindQuestion, streams.KindHandoff, streams.KindSteer}
	for _, spec := range d.Specialists {
		tools := spec.Tools
		if len(tools) == 0 {
			tools = shared
		}
		add(model.AgentCard{
			AgentID: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Description: cardText(spec.Prompt), AcceptsMessageKinds: asked,
			Capabilities: model.AgentCapabilities{Tags: append(append([]string{}, spec.Owns...), tags...), Tools: tools},
		})
	}
	if len(d.Specialists) == 0 {
		add(model.AgentCard{
			AgentID: "worker", Role: "worker", Description: cardText(d.Goal), AcceptsMessageKinds: []string{streams.KindHandoff, streams.KindSteer, streams.KindChallenge},
			Capabilities: model.AgentCapabilities{Tags: tags, Tools: shared},
		})
	}
	add(model.AgentCard{
		AgentID: "steward", Role: "steward", Description: "Builds and leads the team of this domain: " + cardText(d.Goal),
		AcceptsMessageKinds: []string{streams.KindFinding, streams.KindReply, streams.KindSteer},
		Capabilities:        model.AgentCapabilities{Tags: []string{"team_design", "coordination"}},
	})
	add(model.AgentCard{
		AgentID: "discovery", Role: "discovery", Description: "Searches the data of this domain for patterns and tests them on held-back records.",
		AcceptsMessageKinds: []string{streams.KindFinding, streams.KindChallenge, streams.KindHypothesis, streams.KindPatternShared},
		Capabilities:        model.AgentCapabilities{Tags: append([]string{"pattern_discovery"}, d.PatternVocab.Mechanisms...)},
	})
	if d.SwarmPolicy.CriticEnabled == nil || *d.SwarmPolicy.CriticEnabled {
		add(model.AgentCard{
			AgentID: "critic", Role: "critic", Description: "Challenges the findings of discovery.", AuthorityCeiling: model.CeilingReview,
			AcceptsMessageKinds: []string{streams.KindFinding, streams.KindRevision}, Capabilities: model.AgentCapabilities{Tags: []string{"falsification"}},
		})
	}
	if d.AdversarialVerifier.Enabled || d.Arbiter.ColdVerifier {
		add(model.AgentCard{
			AgentID: "verifier", Role: "verifier", Description: "Checks a proposed answer against the evidence of its case.", AuthorityCeiling: model.CeilingReview,
			AcceptsMessageKinds: []string{streams.KindRevision, streams.KindHandoff}, Capabilities: model.AgentCapabilities{Tags: []string{"verification"}},
		})
	}
	ceiling := model.CeilingReview
	if agentsDecide(d) {
		ceiling = model.CeilingDecide
	}
	add(model.AgentCard{
		AgentID: "arbiter", Role: "arbiter", Description: "Settles disputes and, where the domain lets agents decide, paused tool calls.", AuthorityCeiling: ceiling,
		AcceptsMessageKinds: []string{streams.KindChallenge, streams.KindHandoff}, Capabilities: model.AgentCapabilities{Tags: []string{"adjudication"}},
	})
	return cards
}

func cardText(text string) string {
	text = strings.Join(strings.Fields(redact.PersonalText(redact.Text(text))), " ")
	if len(text) > maxCardDescription {
		text = strings.ToValidUTF8(text[:maxCardDescription], "") + "..."
	}
	return text
}

func sourceNames(d model.Domain) []string {
	var names []string
	for _, source := range d.Sources {
		if name := first(optString(source["name"]), optString(source["id"])); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func optString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// known sorts the names and drops empty and repeated ones. It is never nil, so a
// card shows an empty list instead of null.
func known(names []string) []string {
	out := []string{}
	for _, name := range names {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
