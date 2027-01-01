package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestModelFallbackOnRefusalAndProviderError(t *testing.T) {
	f := openEngineFactory(t)
	f.Provider = &fallbackScript{name: "primary", resp: providers.Response{Text: "I must refuse this."}}
	f.Roles = providers.RoleSet{Default: f.Provider, Worker: f.Provider}
	f.Fallback = &fallbackScript{name: "secondary", resp: providers.Response{Text: `{"answer":"complete","reasons":["fallback"],"doubt":0.1,"cited_evidence":[]}`}}
	d, _, err := f.Define(DefineInput{
		Goal: "g", CaseDefinition: "item", AllowedAnswers: []string{"complete"}, AllowedActions: []string{"mark"},
		Authorities: map[string][]string{"owner": {"decide"}}, People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		SpendingLimit: 50, HMax: 0.1, ExpertTimeLimit: 10, DomainID: "fallback-domain",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := model.Case{ID: "case-fallback", DomainID: d.ID}
	resp, err := f.completeTurnWithFallback(c, d, providers.Request{Purpose: "turn"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Text, "fallback") {
		t.Fatalf("fallback resp=%#v", resp)
	}
}

type fallbackScript struct {
	name string
	resp providers.Response
	err  error
}

func (s *fallbackScript) Name() string { return s.name }

func (s *fallbackScript) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	return s.resp, s.err
}
