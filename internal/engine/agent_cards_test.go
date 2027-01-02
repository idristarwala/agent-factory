package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func TestEveryAgentOfADomainHasACard(t *testing.T) {
	d := model.Domain{
		ID: "dom", Goal: "Plan stock", GovernanceMode: model.GovernanceAutonomous, AdversarialVerifier: model.AdversarialVerifier{Enabled: true},
		ReadOnlyTools: []string{"read_stock"}, Sources: []map[string]any{{"name": "orders"}}, SwarmPolicy: model.SwarmPolicy{Subscriptions: []string{"patterns.validated"}},
		Specialists: []model.SpecialistTemplate{
			{ID: "trend", Role: "analyst", Prompt: "Find the\ntrend. Ask ann@example.com.", Tools: []string{"detect_changepoints"}, Owns: []string{"demand"}}, {ID: "reader"},
		},
	}
	ceilings := map[string]string{"trend": "propose", "reader": "propose", "steward": "propose", "discovery": "propose", "critic": "review", "verifier": "review", "arbiter": "decide"}
	cards := agentCards("acme", d)
	if len(cards) != len(ceilings) {
		t.Fatalf("%d cards: %+v", len(cards), cards)
	}
	for _, card := range cards {
		if card.TenantID != "acme" || card.DomainID != "dom" || card.Role == "" || len(card.AcceptsMessageKinds) == 0 || card.GovernanceMode != model.GovernanceAutonomous ||
			card.AuthorityCeiling != ceilings[card.AgentID] || card.SubscribedTopics[0] != "patterns.validated" || card.Inbox != "agents/dom/"+card.AgentID+"/inbox" ||
			card.Capabilities.DataScopes[0] != "orders" || card.Capabilities.Tools == nil {
			t.Errorf("card %+v", card)
		}
	}
	if trend := cards[0]; strings.Contains(trend.Description, "ann@") || !strings.HasPrefix(trend.Description, "Find the trend.") || trend.Capabilities.Tools[0] != "detect_changepoints" || trend.Capabilities.Tags[0] != "demand" {
		t.Errorf("card %+v", trend)
	}
	if reader := cards[1]; reader.Capabilities.Tools[0] != "read_stock" {
		t.Errorf("an agent without its own list shows %v", reader.Capabilities.Tools)
	}
	if solo := agentCards("", model.Domain{ID: "solo"}); solo[0].AgentID != "worker" || solo[len(solo)-1].AuthorityCeiling != model.CeilingReview {
		t.Errorf("a domain without a team has %+v", solo)
	}
}

func TestAgentsAreFoundOnlyInTheirOwnTenant(t *testing.T) {
	f := topicFactory(t)
	tenant := f.WithTenant(store.WithTenant(context.Background(), "someone-else"))
	stranger := topicDomain(t, tenant)
	plain, subscribed := topicDomain(t, f), topicDomain(t, f, "area.patterns.validated")
	gone := topicDomain(t, f)
	gone.Disabled = true
	if err := f.save("domain", gone.ID, gone); err != nil {
		t.Fatal(err)
	}
	domainsOf := func(f *Factory, q model.AgentQuery) map[string]int {
		cards, err := f.DiscoverAgents(q)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, card := range cards {
			out[card.DomainID]++
		}
		return out
	}
	if got := domainsOf(f, model.AgentQuery{}); len(got) != 2 || got[plain.ID] == 0 || got[subscribed.ID] == 0 {
		t.Errorf("found %v", got)
	}
	if got := domainsOf(f, model.AgentQuery{DomainID: stranger.ID}); len(got) != 0 {
		t.Errorf("found another tenant's agents: %v", got)
	}
	if got := domainsOf(tenant, model.AgentQuery{Role: "discovery"}); len(got) != 1 || got[stranger.ID] != 1 {
		t.Errorf("the other tenant found %v", got)
	}
	if got := domainsOf(f, model.AgentQuery{Topic: "area.patterns.validated", Capability: "Pattern-discovery"}); len(got) != 1 || got[subscribed.ID] != 1 {
		t.Errorf("found %v", got)
	}
	if got := domainsOf(f, model.AgentQuery{Capability: "pattern juggling"}); len(got) != 0 {
		t.Errorf("found %v", got)
	}
}

func TestADomainChoosesTheTopicsOfItsPatterns(t *testing.T) {
	f := topicFactory(t)
	finder, forecaster := topicDomain(t, f), topicDomain(t, f, "area.patterns.validated")
	finder.SwarmPolicy.PublishTopics = []string{"area.patterns.validated", topicValidatedPatterns}
	if err := f.save("domain", finder.ID, finder); err != nil {
		t.Fatal(err)
	}
	f.sharePatterns(confirmedRun(finder.ID))
	got := patternsOn(t, f, forecaster.ID)
	if len(got) != 1 || len(got[0].Provenance.ParentMessageIDs) != 1 || got[0].Provenance.TaintLevel != model.TaintUntrusted {
		t.Fatalf("the subscriber got %+v", got)
	}
	off, err := f.Store.GetStreamConsumerOffset(f.StreamBus().TopicStreamID("area.patterns.validated"), "domain:"+forecaster.ID)
	if err != nil || off == nil || off.Seq != 1 {
		t.Fatalf("offset %+v, %v", off, err)
	}
	if _, err := f.StreamBus().Publish(context.Background(), f.StreamBus().TopicStreamID("area.patterns.validated"), streams.AgentMessage{Kind: streams.KindPatternShared, Payload: map[string]any{"holdout_labels": []int{1}}}); err == nil {
		t.Fatal("held-out labels were published")
	}
}
