package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestRotateSecretsKeepsTriggerSecretsPerTenant(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		triggerID := "hook-shared-" + filepath.Base(dsn) + "-" + t.Name()
		acme := st.For(store.WithTenant(context.Background(), "acme-rotate-"+filepath.Base(dsn)))
		beta := st.For(store.WithTenant(context.Background(), "beta-rotate-"+filepath.Base(dsn)))
		now := "2027-01-01T00:00:00.000000000Z"
		if err := acme.PutTrigger(model.InboundTrigger{
			ID: triggerID, DomainID: "shop", Kind: "webhook", Enabled: true,
			Secret: "secret-acme", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if err := beta.PutTrigger(model.InboundTrigger{
			ID: triggerID, DomainID: "shop", Kind: "webhook", Enabled: true,
			Secret: "secret-beta", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}

		if _, err := st.RotateSecrets(); err != nil {
			_ = st.Close()
			t.Fatalf("%s rotate: %v", dsn, err)
		}

		gotAcme, err := acme.GetTrigger(triggerID)
		if err != nil || gotAcme == nil || gotAcme.Secret != "secret-acme" {
			_ = st.Close()
			t.Fatalf("%s acme %#v %v", dsn, gotAcme, err)
		}
		gotBeta, err := beta.GetTrigger(triggerID)
		_ = st.Close()
		if err != nil || gotBeta == nil || gotBeta.Secret != "secret-beta" {
			t.Fatalf("%s beta %#v %v", dsn, gotBeta, err)
		}
	}
}
