package api_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"net/http/httptest"
)

type rateLimitProvider struct{}

func (rateLimitProvider) Name() string { return "openai-compatible" }

func (rateLimitProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	return providers.Response{}, &providers.ProviderError{Kind: providers.ErrRate, Message: "provider status 429: slow down"}
}

func TestProposeRateLimitMapsToHTTP429(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "rate.db"), rateLimitProvider{}, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 20, HMax: 0.05, ExpertTimeLimit: 10,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("parcel-429", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	src.Put("parcel-429", source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "parcel-429", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	token, err := f.IssueToken("owner-1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)
	code, out := postStatus(t, token, srv.URL+"/api/propose", map[string]any{"case_id": c.ID})
	if code != 429 {
		t.Fatalf("status=%d body=%#v", code, out)
	}
}
