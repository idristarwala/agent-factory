package governance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type criticModel struct {
	resp  providers.Response
	err   error
	calls int
	last  providers.Request
}

func (m *criticModel) Name() string  { return "scripted" }
func (m *criticModel) Model() string { return "critic-1" }
func (m *criticModel) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	m.calls++
	m.last = req
	return m.resp, m.err
}

func says(t *testing.T, objections ...map[string]any) providers.Response {
	t.Helper()
	list := []any{}
	for _, o := range objections {
		list = append(list, o)
	}
	raw, err := json.Marshal(map[string]any{"objections": list})
	if err != nil {
		t.Fatal(err)
	}
	return providers.Response{Text: string(raw)}
}

type criticHost struct {
	*fakeHost
	facts []model.Evidence
}

func (h *criticHost) SnapshotFacts(context.Context, string) ([]model.Evidence, error) {
	return h.facts, nil
}

func criticSetup(t *testing.T, m *criticModel) (*Service, model.Domain, model.Case, model.Action) {
	t.Helper()
	h := newFakeHost(openGovStore(t))
	h.people["owner-1"] = ownerPerson()
	h.provider = m
	s := serviceWith(h)
	s.Host = &criticHost{fakeHost: h, facts: []model.Evidence{
		{ID: "ev-1", Name: "status", Status: model.EvidencePresent, Value: "order is cancelled by the buyer"},
		{ID: "ev-2", Name: "total", Status: model.EvidencePresent, Value: 42.5},
	}}
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceAutonomous, SpendingLimit: 10, Critic: model.CriticConfig{Enabled: true}}
	c := model.Case{ID: "c1", DomainID: "d1", SnapshotID: "snap-1"}
	return s, d, c, model.Action{ID: "a1", CaseID: "c1", DomainID: "d1", Target: "mail", Reversibility: model.Irreversible}
}

func TestLiveCriticReadsTheEvidenceAndItsFactsAreChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		objection map[string]any
		blocks    bool
	}{
		"quoted value is there": {map[string]any{"label": "fact", "claim": "the buyer cancelled", "source_id": "ev-1", "quote": "cancelled by the buyer", "damage": 8}, true},
		"number matches":        {map[string]any{"label": "fact", "claim": "the total is wrong", "source_id": "ev-2", "quote": "42.50", "damage": 8}, true},
		"quoted value is not":   {map[string]any{"label": "fact", "claim": "the buyer died", "source_id": "ev-1", "quote": "buyer is deceased", "damage": 9}, false},
		"source is unknown":     {map[string]any{"label": "fact", "claim": "fraud", "source_id": "ev-9", "quote": "fraud", "damage": 9}, false},
		"only a guess":          {map[string]any{"label": "guess", "claim": "it may be late", "source_id": "", "quote": "", "damage": 9}, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := &criticModel{resp: says(t, tc.objection)}
			s, d, c, a := criticSetup(t, m)
			err := s.GateCriticForExecute(c, d, a, map[string]any{"send": "notice"})
			if (err != nil) != tc.blocks {
				t.Fatalf("err = %v, want blocked=%v", err, tc.blocks)
			}
			if m.calls != 1 || m.last.Purpose != providers.PurposeActionCritic {
				t.Fatalf("calls=%d purpose=%q", m.calls, m.last.Purpose)
			}
			sent, _ := json.Marshal(m.last.Snapshot)
			if !strings.Contains(string(sent), "cancelled by the buyer") || !strings.Contains(string(sent), "notice") {
				t.Fatalf("critic did not receive the evidence and the action: %s", sent)
			}
		})
	}
}

func TestCriticWithoutAUsableAnswerStopsTheAction(t *testing.T) {
	ok := says(t)
	cut := ok
	cut.Truncated = true
	for name, m := range map[string]*criticModel{
		"error":     {err: errors.New("timeout")},
		"failed":    {resp: providers.Response{Failed: true, FailureReason: "filtered", Text: ok.Text}},
		"truncated": {resp: cut},
		"prose":     {resp: providers.Response{Text: "looks fine to me"}},
		"no list":   {resp: providers.Response{Text: `{"verdict":"ok"}`}},
		"bad item":  {resp: says(t, map[string]any{"label": "fact"})},
	} {
		t.Run(name, func(t *testing.T) {
			s, d, c, a := criticSetup(t, m)
			if err := s.GateCriticForExecute(c, d, a, map[string]any{"send": "notice"}); err == nil {
				t.Fatal("the action went ahead")
			}
			d.GovernanceMode = model.GovernanceHybrid
			if err := s.GateCriticForExecute(c, d, a, map[string]any{"send": "notice"}); err == nil {
				t.Fatal("the action went ahead without a person")
			}
		})
	}
	s, d, c, a := criticSetup(t, &criticModel{resp: ok})
	if err := s.GateCriticForExecute(c, d, a, map[string]any{"send": "notice"}); err != nil {
		t.Fatalf("a critic with no objection blocked the action: %v", err)
	}
}

func TestCriticApprovalCoversOnlyTheReviewedAction(t *testing.T) {
	m := &criticModel{resp: says(t, map[string]any{"label": "fact", "claim": "cancelled", "source_id": "ev-1", "quote": "cancelled by the buyer", "damage": 8})}
	s, d, c, _ := criticSetup(t, m)
	d.GovernanceMode = model.GovernanceHybrid
	gate := func(to string) bool {
		t.Helper()
		deferred, err := s.GateCriticForTool(c, d, "send", map[string]any{"to": to})
		if err != nil {
			t.Fatal(err)
		}
		return deferred == nil
	}
	if gate("alice") {
		t.Fatal("an objection with proof let the call through")
	}
	reviews, err := s.ListCriticReviews(c.ID)
	if err != nil || len(reviews) != 1 {
		t.Fatalf("reviews = %#v, %v", reviews, err)
	}
	if _, err := s.ApproveCriticReview(reviews[0].ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if !gate("alice") {
		t.Fatal("the approved call is still blocked")
	}
	if gate("mallory") {
		t.Fatal("the approval for one call covered another")
	}
}
