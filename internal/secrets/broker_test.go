package secrets

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestTokenBrokerLeaseLifecycle(t *testing.T) {
	broker, err := StartBroker(func(provider, tenant, domain string, scopes []string) (Credential, error) {
		_ = tenant
		_ = domain
		_ = scopes
		return Credential{AccessToken: "short-lived-" + provider, ExpiresIn: 60}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })

	id, token, err := broker.Mint("warehouse", []string{"read"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 {
		t.Fatalf("expected 32-byte hex token, got %d chars", len(token))
	}
	if !strings.Contains(redact.Text("tok "+token), "[redacted]") {
		t.Fatal("minted lease was not registered with the redactor")
	}

	ok := postToken(t, broker.URL(), token, "warehouse", []string{"read"})
	if ok.StatusCode != 200 {
		t.Fatalf("status %d", ok.StatusCode)
	}
	var body map[string]any
	_ = json.NewDecoder(ok.Body).Decode(&body)
	_ = ok.Body.Close()
	if body["access_token"] != "short-lived-warehouse" {
		t.Fatalf("body %#v", body)
	}

	denied := postToken(t, broker.URL(), token, "other", []string{"read"})
	if denied.StatusCode != 403 {
		t.Fatalf("unauthorized provider status %d", denied.StatusCode)
	}
	_ = denied.Body.Close()

	scope := postToken(t, broker.URL(), token, "warehouse", []string{"write"})
	if scope.StatusCode != 403 {
		t.Fatalf("unauthorized scope status %d", scope.StatusCode)
	}
	_ = scope.Body.Close()

	broker.Revoke(id)
	revoked := postToken(t, broker.URL(), token, "warehouse", []string{"read"})
	if revoked.StatusCode != 401 {
		t.Fatalf("revoked status %d", revoked.StatusCode)
	}
	_ = revoked.Body.Close()
}

func TestTokenBrokerMintForPassesTenantAndDomain(t *testing.T) {
	var gotTenant, gotDomain string
	broker, err := StartBroker(func(provider, tenant, domain string, scopes []string) (Credential, error) {
		gotTenant, gotDomain = tenant, domain
		_ = scopes
		return Credential{AccessToken: provider + "/" + tenant + "/" + domain, ExpiresIn: 60}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })

	_, token, err := broker.MintFor("warehouse", "acme", "shop", []string{"read"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ok := postToken(t, broker.URL(), token, "warehouse", []string{"read"})
	if ok.StatusCode != 200 {
		t.Fatalf("status %d", ok.StatusCode)
	}
	var body map[string]any
	_ = json.NewDecoder(ok.Body).Decode(&body)
	_ = ok.Body.Close()
	if gotTenant != "acme" || gotDomain != "shop" {
		t.Fatalf("resolver tenant=%q domain=%q", gotTenant, gotDomain)
	}
	if body["access_token"] != "warehouse/acme/shop" {
		t.Fatalf("body %#v", body)
	}
}

func TestSanitizeEnvDropsRefreshTokens(t *testing.T) {
	env := []string{"PATH=/bin", "MCP_REFRESH_TOKEN=super-secret", "OPENAI_API_KEY=sk-abc", "HOME=/tmp"}
	got := SanitizeEnv(env, "http://127.0.0.1:9", "lease-token", "warehouse", nil)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "super-secret") || strings.Contains(joined, "sk-abc") {
		t.Fatalf("raw secrets leaked into subprocess env: %s", joined)
	}
	if !strings.Contains(joined, "AGENT_FACTORY_LEASE_TOKEN=lease-token") {
		t.Fatalf("lease token missing: %s", joined)
	}
}

func postToken(t *testing.T, base, token, provider string, scopes []string) *http.Response {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"provider": provider, "scopes": scopes})
	req, err := http.NewRequest(http.MethodPost, base+"/v1/token", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp
}

func TestTokenBrokerForgetsRevokedAndExpiredLeases(t *testing.T) {
	broker, err := StartBroker(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	_, expired, _ := broker.Mint("a", nil, time.Nanosecond)
	time.Sleep(time.Millisecond)
	id, revoked, _ := broker.Mint("b", nil, time.Minute)
	broker.Revoke(id)
	_, live, _ := broker.Mint("c", nil, time.Minute)
	broker.mu.Lock()
	n := len(broker.leases)
	broker.mu.Unlock()
	if n != 1 {
		t.Fatalf("broker holds %d leases, want 1", n)
	}
	if redact.Text(expired) != expired || redact.Text(revoked) != revoked || redact.Text(live) == live {
		t.Fatal("only the live token should stay registered for redaction")
	}
}
