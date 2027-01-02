package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestTokenAllowsEmptyTokenFailsClosed(t *testing.T) {
	f := openSecurityFactory(t, filepath.Join(t.TempDir(), "token-allows.db"))
	if f.TokenAllows(model.APIToken{}, "decide") {
		t.Fatal("empty token must not allow decide")
	}
	if f.TokenAllows(model.APIToken{Scopes: []string{"decide"}}, "decide") {
		t.Fatal("token without id must not allow decide")
	}
	if !f.TokenAllows(FullAuthorityToken("owner-1", ""), "owner") {
		t.Fatal("explicit full-authority token should allow owner")
	}
}

func TestNamedTenantTokenAuthUpdatesLastUsed(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
		if err := tenant.RegisterPerson(model.Person{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner"}}); err != nil {
			t.Fatal(err)
		}
		tok, err := tenant.IssueNamedToken("owner-a", "owner-a", "decide", []string{"decide"}, "")
		if err != nil {
			t.Fatal(err)
		}
		person, named, err := f.AuthenticateBearer(tok.Token)
		if err != nil || person.ID != "owner-a" || named.TenantID != "tenant-a" {
			t.Fatalf("%s auth person=%#v named=%#v err=%v", dsn, person, named, err)
		}
		if f.TokenAllows(named, "owner") {
			t.Fatal("decide token allowed owner")
		}
		row, err := tenant.Store.GetAPIToken(named.ID)
		if err != nil || row == nil || row.LastUsedAt == "" {
			t.Fatalf("%s last_used_at not updated in tenant: %#v %v", dsn, row, err)
		}
		leaked, err := f.Store.GetAPIToken(named.ID)
		if err != nil {
			t.Fatal(err)
		}
		if leaked != nil {
			t.Fatalf("%s default tenant saw tenant token %#v", dsn, leaked)
		}
	}
}

func TestSessionBindsTokenTenantAndScopes(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
		if err := tenant.RegisterPerson(model.Person{ID: "clerk-a", Name: "Clerk A", Authorities: []string{"clerk"}}); err != nil {
			t.Fatal(err)
		}
		tok, err := tenant.IssueNamedToken("", "clerk-a", "decide", []string{"decide"}, "")
		if err != nil {
			t.Fatal(err)
		}
		person, named, err := f.AuthenticateBearer(tok.Token)
		if err != nil {
			t.Fatal(err)
		}
		cookie, err := tenant.CreateSessionFromToken(person.ID, named)
		if err != nil {
			t.Fatal(err)
		}
		got, _, sessionTok, err := f.AuthenticateSessionFull(cookie)
		if err != nil || got.ID != "clerk-a" {
			t.Fatalf("%s session person=%#v err=%v", dsn, got, err)
		}
		if sessionTok.TenantID != "tenant-a" {
			t.Fatalf("%s session tenant=%q", dsn, sessionTok.TenantID)
		}
		if f.TokenAllows(sessionTok, "owner") || !f.TokenAllows(sessionTok, "decide") {
			t.Fatalf("%s session scopes=%v", dsn, sessionTok.Scopes)
		}
		if _, err := f.GetActor("clerk-a"); err == nil {
			t.Fatalf("%s default tenant loaded tenant actor", dsn)
		}
	}
}

func TestTenantRuntimeMapsStayIsolated(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		fa := f.WithTenant(store.WithTenant(nil, "tenant-a"))
		fb := f.WithTenant(store.WithTenant(nil, "tenant-b"))
		if err := fa.RegisterPerson(model.Person{ID: "shared", Name: "A", Authorities: []string{"owner"}}); err != nil {
			t.Fatal(err)
		}
		if err := fb.RegisterPerson(model.Person{ID: "shared", Name: "B", Authorities: []string{"clerk"}}); err != nil {
			t.Fatal(err)
		}
		pa, err := fa.GetActor("shared")
		if err != nil || pa.Name != "A" {
			t.Fatalf("%s tenant a person=%#v err=%v", dsn, pa, err)
		}
		pb, err := fb.GetActor("shared")
		if err != nil || pb.Name != "B" {
			t.Fatalf("%s tenant b person=%#v err=%v", dsn, pb, err)
		}

		srcA := source.NewMemory()
		srcB := source.NewMemory()
		fa.RegisterSource("shared-domain", srcA)
		fb.RegisterSource("shared-domain", srcB)
		if fa.sourceFor("shared-domain") == fb.sourceFor("shared-domain") {
			t.Fatalf("%s tenants shared a source", dsn)
		}
		if fa.CustomSources[fa.mapKey("shared-domain")] == fb.CustomSources[fb.mapKey("shared-domain")] {
			t.Fatalf("%s tenants shared a custom source", dsn)
		}

		fa.RegisterTarget("shared-target", target.NewFake())
		fb.RegisterTarget("shared-target", target.NewFake())
		if fa.targetFor("shared-target") == fb.targetFor("shared-target") {
			t.Fatalf("%s tenants shared a target", dsn)
		}

		fa.mu.Lock()
		fa.Domains[fa.mapKey("shared-domain")] = LoadedDomain{ID: "shared-domain", Skill: "a"}
		fa.Declaratives[fa.mapKey("shared-domain")] = nil
		fa.runtimeReady[fa.mapKey("shared-domain")] = true
		fa.mu.Unlock()
		fb.mu.Lock()
		fb.Domains[fb.mapKey("shared-domain")] = LoadedDomain{ID: "shared-domain", Skill: "b"}
		fb.runtimeReady[fb.mapKey("shared-domain")] = false
		fb.mu.Unlock()
		if fa.loadedDomain("shared-domain").Skill != "a" || fb.loadedDomain("shared-domain").Skill != "b" {
			t.Fatalf("%s tenants shared loaded domains", dsn)
		}
		if !fa.runtimeIsReady("shared-domain") || fb.runtimeIsReady("shared-domain") {
			t.Fatalf("%s tenants shared runtimeReady", dsn)
		}

		fa.mcpMu.Lock()
		fa.mcpSess[fa.mapKey("shared-domain")] = &mcpSession{}
		fa.mcpMu.Unlock()
		fb.mcpMu.Lock()
		shared := fb.mcpSess[fb.mapKey("shared-domain")]
		fb.mcpMu.Unlock()
		if shared != nil {
			t.Fatalf("%s tenants shared an MCP session", dsn)
		}

		fa.oauthMu.Lock()
		fa.oauthClients[oauthClientKey("tenant-a", "shared-domain", "tools")] = nil
		_, leaked := fa.oauthClients[oauthClientKey("tenant-b", "shared-domain", "tools")]
		fa.oauthMu.Unlock()
		if leaked {
			t.Fatalf("%s tenants shared an oauth client key", dsn)
		}
	}
}

func TestWebhookResolvesTriggerTenant(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
		if err := tenant.RegisterPerson(model.Person{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner", "decide", "act", "policy"}}); err != nil {
			t.Fatal(err)
		}
		d, _, err := tenant.Define(DefineInput{
			Goal:           "Decide whether a synthetic parcel record is complete",
			Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
			People:         []model.Person{{ID: "owner-a", Name: "Owner A", Authorities: []string{"owner", "decide", "act", "policy"}}},
			AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
			CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tenant.UpsertTrigger("owner-a", model.InboundTrigger{
			ID: "hook-a", DomainID: d.ID, Kind: "webhook", Enabled: true, Secret: "tenant-secret", ItemID: "parcel-a",
		}); err != nil {
			t.Fatal(err)
		}
		if tr, err := f.Store.GetTrigger("hook-a"); err != nil || tr != nil {
			t.Fatalf("%s default tenant saw webhook trigger %#v %v", dsn, tr, err)
		}
		body := []byte(`{"item_id":"parcel-a"}`)
		ts := fmt.Sprintf("%d", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
		run, err := f.IngestWebhook(d.ID, "hook-a", auth.SignWebhook("tenant-secret", ts, body), ts, "idem-a", body)
		if err != nil {
			t.Fatalf("%s tenant webhook: %v", dsn, err)
		}
		if run.TriggerID != "hook-a" {
			t.Fatalf("%s run=%#v", dsn, run)
		}
		got, err := tenant.Store.GetTrigger("hook-a")
		if err != nil || got == nil {
			t.Fatalf("%s tenant trigger missing after ingest: %#v %v", dsn, got, err)
		}
	}
}

func openSecurityFactory(t *testing.T, dsn string) *Factory {
	t.Helper()
	if dsn == "" {
		dsn = filepath.Join(t.TempDir(), "security.db")
	}
	f, err := Open(dsn, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func securityBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "security.db")}
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		out = append(out, dsn)
	}
	return out
}
