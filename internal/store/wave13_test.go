package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestWave13IdentityAndReviewTablesBothBackends(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s", dsn, version)
		}
		tok := store.APIToken{
			ID: "tok-1-" + t.Name(), ActorID: "owner-1", Name: "ci", TokenHash: "hash-" + t.Name(),
			Scopes: []string{"decide"}, CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := st.PutAPIToken(tok); err != nil {
			t.Fatal(err)
		}
		got, err := st.APITokenByHash(tok.TokenHash)
		if err != nil || got == nil || got.Name != "ci" {
			t.Fatalf("%s token round trip: %#v %v", dsn, got, err)
		}
		if err := st.PutReviewClaim(store.ReviewClaim{
			CaseID: "case-1-" + t.Name(), ClaimedBy: "clerk-1", ClaimedUntil: "2026-01-01T01:00:00.000000000Z",
			ClaimedAt: "2026-01-01T00:00:00.000000000Z",
		}); err != nil {
			t.Fatal(err)
		}
		claim, err := st.GetReviewClaim("case-1-" + t.Name())
		if err != nil || claim == nil || claim.ClaimedBy != "clerk-1" {
			t.Fatalf("%s claim round trip: %#v %v", dsn, claim, err)
		}
		if err := st.PutOIDCState("st-"+t.Name(), "nonce", "verifier", tok.CreatedAt, "2026-01-01T00:10:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		nonce, verifier, _, err := st.TakeOIDCState("st-" + t.Name())
		if err != nil || nonce != "nonce" || verifier != "verifier" {
			t.Fatalf("%s oidc state: %s %s %v", dsn, nonce, verifier, err)
		}
		if err := st.PutForceOverride(store.ForceOverride{
			ID: "ovr-" + t.Name(), Kind: "activate_lesson", SubjectID: "les-1", DomainID: "dom-1",
			ActorID: "owner-1", Signature: "sig", Reason: "review", Payload: "{}", Status: "pending_second_approval",
			CreatedAt: tok.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		ovr, err := st.GetForceOverride("ovr-" + t.Name())
		if err != nil || ovr == nil || ovr.Status != "pending_second_approval" {
			t.Fatalf("%s override: %#v %v", dsn, ovr, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
