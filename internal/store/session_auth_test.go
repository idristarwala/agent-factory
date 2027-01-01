package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSessionAuthAndTriggerTenantLookup(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.PutSessionAuth(store.SessionAuth{
			ID: "ses-auth", ActorID: "owner-1", TokenHash: "hash", ExpiresAt: "2099-01-01T00:00:00.000000000Z",
			CreatedAt: "2026-01-01T00:00:00.000000000Z", TokenID: "tok-1", Scopes: []string{"decide"}, FullAuthority: false,
		}); err != nil {
			t.Fatal(err)
		}
		got, err := st.LookupSession("ses-auth")
		if err != nil || got == nil || got.TokenID != "tok-1" || got.FullAuthority || len(got.Scopes) != 1 || got.Scopes[0] != "decide" {
			t.Fatalf("%s session %#v %v", dsn, got, err)
		}
		if err := st.PutTrigger(model.InboundTrigger{
			ID: "hook-1", DomainID: "dom-hook", Kind: "webhook", Enabled: true, Secret: "s",
			CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z",
		}); err != nil {
			t.Fatal(err)
		}
		tenant, ok, err := st.FindTriggerTenant("dom-hook", "hook-1")
		if err != nil || !ok || tenant != "" {
			t.Fatalf("%s trigger tenant %q ok=%v err=%v", dsn, tenant, ok, err)
		}
		_ = st.Close()
	}
}
