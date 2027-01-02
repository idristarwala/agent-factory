package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestLeaseResolvesTenantOAuthClient(t *testing.T) {
	for _, dsn := range leaseTestBackends(t) {
		f := openLeaseFactory(t, dsn)
		tenant := "acme-resolve"
		tenantF := f.WithTenant(store.WithTenant(context.Background(), tenant))
		putOAuthClient(t, tenantF, tenant, "shop", "warehouse", "token-acme")

		cred, err := tenantF.resolveLeaseCredential("warehouse", tenant, "shop", []string{"tools"})
		if err != nil || cred.AccessToken != "token-acme" {
			t.Fatalf("%s resolve %#v %v", dsn, cred, err)
		}

		got := redeemLease(t, tenantF, "shop", "warehouse")
		if got != "token-acme" {
			t.Fatalf("%s redeemed %q", dsn, got)
		}
	}
}

func TestLeaseCannotResolveAnotherTenantCredential(t *testing.T) {
	for _, dsn := range leaseTestBackends(t) {
		f := openLeaseFactory(t, dsn)
		acme := f.WithTenant(store.WithTenant(context.Background(), "acme-iso"))
		beta := f.WithTenant(store.WithTenant(context.Background(), "beta-iso"))
		putOAuthClient(t, acme, "acme-iso", "shop", "warehouse", "token-acme")
		putOAuthClient(t, beta, "beta-iso", "shop", "warehouse", "token-beta")

		if err := acme.Store.PutConnectorSecret("mcp_oauth", "shop/warehouse", "access_token", "secret-acme"); err != nil {
			t.Fatal(err)
		}
		if err := beta.Store.PutConnectorSecret("mcp_oauth", "shop/warehouse", "access_token", "secret-beta"); err != nil {
			t.Fatal(err)
		}

		cred, err := beta.resolveLeaseCredential("warehouse", "beta-iso", "shop", []string{"tools"})
		if err != nil || cred.AccessToken != "token-beta" {
			t.Fatalf("%s beta oauth %#v %v", dsn, cred, err)
		}
		if cred.AccessToken == "token-acme" || cred.AccessToken == "secret-acme" {
			t.Fatalf("%s beta resolved acme credential", dsn)
		}

		// Drop the in-memory client so resolution falls through to connector_secrets.
		beta.oauthMu.Lock()
		delete(beta.oauthClients, oauthClientKey("beta-iso", "shop", "warehouse"))
		beta.oauthMu.Unlock()
		cred, err = beta.resolveLeaseCredential("warehouse", "beta-iso", "shop", []string{"tools"})
		if err != nil || cred.AccessToken != "secret-beta" {
			t.Fatalf("%s beta secret %#v %v", dsn, cred, err)
		}

		_, err = beta.resolveLeaseCredential("warehouse", "beta-iso", "other", []string{"tools"})
		if err == nil {
			t.Fatalf("%s missing credential was not an error", dsn)
		}
	}
}

func TestLeaseEnvFallbackIsTenantScoped(t *testing.T) {
	t.Setenv("AGENT_FACTORY_CONNECTOR_WAREHOUSE_ACCESS_TOKEN", "shared-env-token")
	t.Setenv("AGENT_FACTORY_CONNECTOR_ACME_WAREHOUSE_ACCESS_TOKEN", "colliding-env-token")
	t.Setenv("AGENT_FACTORY_CONNECTOR_ACME_ENV_WAREHOUSE_ACCESS_TOKEN", "acme-env-token")
	for _, dsn := range leaseTestBackends(t) {
		f := openLeaseFactory(t, dsn)
		def, err := f.resolveLeaseCredential("warehouse", "", "shop", []string{"tools"})
		if err != nil || def.AccessToken != "shared-env-token" {
			t.Fatalf("%s default env %#v %v", dsn, def, err)
		}
		// These pairs used to collapse onto AGENT_FACTORY_CONNECTOR_ACME_WAREHOUSE_ACCESS_TOKEN.
		for _, pair := range [][2]string{{"acme", "warehouse"}, {"acme_warehouse", "x"}, {"acme-warehouse", "x"}} {
			_, err = f.resolveLeaseCredential(pair[1], pair[0], "shop", []string{"tools"})
			if err == nil {
				t.Fatalf("%s tenant %q provider %q used a colliding env token", dsn, pair[0], pair[1])
			}
		}
		collidingDefault, err := f.resolveLeaseCredential("acme_warehouse", "", "shop", []string{"tools"})
		if err != nil || collidingDefault.AccessToken != "colliding-env-token" {
			t.Fatalf("%s default colliding name %#v %v", dsn, collidingDefault, err)
		}
	}
}

func TestLeaseHTTPDomainCannotReadUnrelatedEnv(t *testing.T) {
	t.Setenv("UNRELATED_PROCESS_SECRET", "leaked-secret")
	for _, dsn := range leaseTestBackends(t) {
		f := openLeaseFactory(t, dsn)
		f.shareRuntimeMaps()
		f.mu.Lock()
		f.Domains["shop-http"] = LoadedDomain{
			ID: "shop-http", OperatorLoaded: false,
			MCP: []domains.MCPServer{{
				Name: "warehouse",
				OAuth: &domains.MCPOAuth{
					TokenURL: "https://127.0.0.1/token", GrantType: "refresh_token",
					ClientID: "client", ClientSecretEnv: "UNRELATED_PROCESS_SECRET",
				},
			}},
		}
		f.mu.Unlock()
		if err := f.Store.PutConnectorSecret("mcp_oauth", "shop-http/warehouse", "access_token", "stale-token"); err != nil {
			t.Fatal(err)
		}
		if err := f.Store.PutConnectorSecret("mcp_oauth", "shop-http/warehouse", "refresh_token", "refresh-token"); err != nil {
			t.Fatal(err)
		}
		if err := f.Store.PutConnectorSecret("mcp_oauth", "shop-http/warehouse", "expiry", time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		cred, err := f.resolveLeaseCredential("warehouse", "", "shop-http", []string{"tools"})
		if err == nil {
			t.Fatalf("%s HTTP-loaded domain leased %#v", dsn, cred)
		}
		if cred.AccessToken == "leaked-secret" {
			t.Fatalf("%s HTTP-loaded domain read an unrelated process variable", dsn)
		}
	}
}

func TestLeaseRejectsExpiredStoredToken(t *testing.T) {
	for _, dsn := range leaseTestBackends(t) {
		f := openLeaseFactory(t, dsn)
		tenant := "acme-expired"
		view := f.Store.For(store.WithTenant(context.Background(), tenant))
		if err := view.PutConnectorSecret("mcp_oauth", "shop/warehouse", "access_token", "stale-token"); err != nil {
			t.Fatal(err)
		}
		if err := view.PutConnectorSecret("mcp_oauth", "shop/warehouse", "expiry", time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		_, err := f.resolveLeaseCredential("warehouse", tenant, "shop", []string{"tools"})
		if err == nil {
			t.Fatalf("%s expired stored token was returned", dsn)
		}
	}
}

func leaseTestBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "lease.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func openLeaseFactory(t *testing.T, dsn string) *Factory {
	t.Helper()
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	f, err := Open(dsn, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func putOAuthClient(t *testing.T, f *Factory, tenant, domainID, server, token string) {
	t.Helper()
	f.shareRuntimeMaps()
	f.oauthMu.Lock()
	f.oauthClients[oauthClientKey(tenant, domainID, server)] = &mcp.Client{Token: token}
	f.oauthMu.Unlock()
}

func redeemLease(t *testing.T, f *Factory, domainID, server string) string {
	t.Helper()
	client := &mcp.Client{}
	f.attachMCPLease(model.Domain{ID: domainID}, domains.MCPServer{Name: server}, client)
	if client.Broker == nil || client.LeaseToken == "" {
		t.Fatal("lease was not minted")
	}
	payload, _ := json.Marshal(map[string]any{"provider": server, "scopes": []string{"tools"}})
	req, err := http.NewRequest(http.MethodPost, client.Broker.URL()+"/v1/token", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+client.LeaseToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("redeem status %d %s", resp.StatusCode, raw)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	token, _ := body["access_token"].(string)
	return token
}
