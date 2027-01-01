package runtime

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type proposeHost struct {
	*fakeHost
	store *store.Store
	cfg   model.Configuration
	facts []model.Evidence
}

func (h *proposeHost) Store() *store.Store { return h.store }
func (h *proposeHost) Clock() clock.Clock  { return clock.Real{} }
func (h *proposeHost) GetConfig(id string) (model.Configuration, error) {
	if id != h.cfg.ID {
		return model.Configuration{}, h.Refuse("Propose", "missing config")
	}
	return h.cfg, nil
}
func (h *proposeHost) SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return h.facts, nil
}
func (h *proposeHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return h.store.ReserveBudget(domainID, amount, 25)
}
func (h *proposeHost) CompleteCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	parsed := map[string]any{"answer": "approve", "reasons": []any{"offline"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
	return providers.Response{Text: "approve", Parsed: parsed}, nil
}
func (h *proposeHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.CompleteCase("", d, req, facts, lessons)
}
func (h *proposeHost) ApplyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	return answer, nil
}
func (h *proposeHost) Save(kind, id string, value any) error {
	return h.store.Put(kind, id, value)
}
func (h *proposeHost) SaveCase(c model.Case) error {
	h.cases[c.ID] = c
	return h.store.Put("case", c.ID, c)
}
func (h *proposeHost) Get(kind, id string) (map[string]any, error) {
	return h.store.Get(kind, id)
}
func (h *proposeHost) GetProposal(id string) (model.Proposal, error) {
	raw, err := h.store.Get("proposal", id)
	if err != nil || raw == nil {
		return model.Proposal{}, err
	}
	return decode[model.Proposal](raw)
}
func (h *proposeHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	if reservation == "" {
		return nil
	}
	cost := 0.0
	return h.store.SettleBudget(reservation, &cost)
}
func (h *proposeHost) ApplyOutcomeCalibration(d model.Domain, answer any) any { return answer }
func (h *proposeHost) ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return prop, nil
}
func (h *proposeHost) PreserveSettledCase(c model.Case) model.Case { return c }
func (h *proposeHost) SkillAuthority(domainID string) string       { return "operator" }
func (h *proposeHost) CaseImages(c model.Case) []model.ImageEvidence {
	return nil
}
func (h *proposeHost) DomainTools(d model.Domain) ([]RegisteredTool, error) { return nil, nil }
func (h *proposeHost) ProviderFor(role string) providers.Provider           { return providers.NewOffline() }
func (h *proposeHost) WorkerProvider() providers.Provider                   { return providers.NewOffline() }

func TestProposeOfflineAnswerPersistsProposal(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base := newFakeHost()
	d := model.Domain{ID: "dom", CurrentConfigurationID: "cfg", AllowedAnswers: []string{"approve", "reject"}, UnitCosts: map[string]float64{"propose": 1}, SpendingLimit: 25, OfflineRules: []map[string]any{{"when": "default", "answer": "approve"}}}
	c := model.Case{ID: "case-1", DomainID: d.ID, SnapshotID: "snap-1", Input: map[string]any{"sku": "A1"}, Condition: model.CaseInProgress}
	base.domains[d.ID] = d
	base.cases[c.ID] = c
	host := &proposeHost{
		fakeHost: base,
		store:    st,
		cfg:      model.Configuration{ID: "cfg", DomainID: d.ID, Instructions: "decide"},
		facts:    []model.Evidence{{ID: "ev-1", Name: "sku", Status: model.EvidencePresent, Value: "A1"}},
	}
	if err := st.Put("snapshot", "snap-1", model.Snapshot{ID: "snap-1", CaseID: c.ID, EvidenceIDs: []string{"ev-1"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	prop, err := New(host).Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.Answer != "approve" || prop.CaseID != c.ID {
		t.Fatalf("proposal=%+v", prop)
	}
}

func TestProposeRefusesMissingSnapshot(t *testing.T) {
	host := newFakeHost()
	host.cases["case-1"] = model.Case{ID: "case-1", DomainID: "dom"}
	host.domains["dom"] = model.Domain{ID: "dom", CurrentConfigurationID: "cfg"}
	_, err := New(host).Propose("case-1", "")
	if err == nil {
		t.Fatal("expected refusal")
	}
}
