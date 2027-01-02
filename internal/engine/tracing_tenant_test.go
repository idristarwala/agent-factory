package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestCallsForACaseCarryTheStoreTenant(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/tenant.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := (&Factory{Store: st}).WithTenant(store.WithTenant(t.Context(), "acme"))
	if ctx := (factoryActionsHost{f}).CallContext(""); store.TenantFromContext(ctx) != "acme" || obs.Tenant(ctx) != "acme" {
		t.Errorf("store %q, trace %q", store.TenantFromContext(ctx), obs.Tenant(ctx))
	}

	// A design under test has a store of its own, but its spans belong to acme.
	scratch := &Factory{Store: st, throwaway: true, traceCtx: obs.WithTenant(t.Context(), "acme")}
	if ctx := scratch.callContext(""); store.TenantFromContext(ctx) != "" || obs.Tenant(ctx) != "acme" {
		t.Errorf("store %q, trace %q", store.TenantFromContext(ctx), obs.Tenant(ctx))
	}
}
