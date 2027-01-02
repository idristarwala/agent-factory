package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestOIDCReloginReplacesMappedRolesAndKeepsManualOnes(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		cfg := OIDCConfig{AuthorityMap: map[string]string{"owners": "owner", "reviewers": "policy"}}
		first := f.personFromOIDC(cfg, auth.IDTokenClaims{
			Subject: "sso-owner", Name: "SSO Owner", Groups: []string{"owners", "reviewers"},
		})
		if err := f.RegisterPerson(first); err != nil {
			t.Fatal(err)
		}
		if !contains(first.Authorities, "owner") || !contains(first.Authorities, "policy") {
			t.Fatalf("%s first login authorities=%v", dsn, first.Authorities)
		}

		stored, err := f.GetActor(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		stored.Authorities = append(stored.Authorities, "clerk")
		if err := f.RegisterPerson(stored); err != nil {
			t.Fatal(err)
		}

		second := f.personFromOIDC(cfg, auth.IDTokenClaims{
			Subject: "sso-owner", Name: "SSO Owner", Groups: []string{"reviewers"},
		})
		if err := f.RegisterPerson(second); err != nil {
			t.Fatal(err)
		}
		got, err := f.GetActor(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if contains(got.Authorities, "owner") {
			t.Fatalf("%s revoked owner group kept owner: %v", dsn, got.Authorities)
		}
		if !contains(got.Authorities, "policy") {
			t.Fatalf("%s remaining mapped policy missing: %v", dsn, got.Authorities)
		}
		if !contains(got.Authorities, "clerk") {
			t.Fatalf("%s manual clerk grant was dropped: %v", dsn, got.Authorities)
		}

		third := f.personFromOIDC(cfg, auth.IDTokenClaims{
			Subject: "sso-owner", Name: "SSO Owner", Groups: nil,
		})
		if err := f.RegisterPerson(third); err != nil {
			t.Fatal(err)
		}
		got, err = f.GetActor(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if contains(got.Authorities, "owner") || contains(got.Authorities, "policy") {
			t.Fatalf("%s revoked groups kept IdP roles: %v", dsn, got.Authorities)
		}
		if !contains(got.Authorities, "clerk") {
			t.Fatalf("%s manual clerk grant missing after second revoke: %v", dsn, got.Authorities)
		}
	}
}

func TestOIDCEmptyMappedRolesKeepManualOwner(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		cfg := OIDCConfig{AuthorityMap: map[string]string{"owners": "owner"}}
		first := f.personFromOIDC(cfg, auth.IDTokenClaims{Subject: "sso-none", Name: "SSO None"})
		if err := f.RegisterPerson(first); err != nil {
			t.Fatal(err)
		}
		stored, err := f.GetActor(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !stored.OIDCRolesRecorded {
			t.Fatalf("%s first login did not record IdP roles", dsn)
		}
		stored.Authorities = append(stored.Authorities, "owner")
		if err := f.RegisterPerson(stored); err != nil {
			t.Fatal(err)
		}
		second := f.personFromOIDC(cfg, auth.IDTokenClaims{Subject: "sso-none", Name: "SSO None"})
		if err := f.RegisterPerson(second); err != nil {
			t.Fatal(err)
		}
		got, err := f.GetActor(first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !contains(got.Authorities, "owner") {
			t.Fatalf("%s manual owner grant was dropped: %v", dsn, got.Authorities)
		}
	}
}

func TestOIDCLegacyUnionDropsRevokedMappedRole(t *testing.T) {
	f := openSecurityFactory(t, "")
	if f.Store == nil {
		t.Fatal("missing store")
	}
	cfg := OIDCConfig{AuthorityMap: map[string]string{"owners": "owner"}}
	legacy := model.Person{
		ID: "oidc-legacy", Name: "Legacy", Authorities: []string{"owner", "clerk"}, OIDCSubject: "legacy",
	}
	if err := f.RegisterPerson(legacy); err != nil {
		t.Fatal(err)
	}
	got := f.personFromOIDC(cfg, auth.IDTokenClaims{Subject: "legacy", Name: "Legacy"})
	if contains(got.Authorities, "owner") {
		t.Fatalf("legacy revoked owner kept: %v", got.Authorities)
	}
	if !contains(got.Authorities, "clerk") {
		t.Fatalf("legacy manual clerk dropped: %v", got.Authorities)
	}
}
