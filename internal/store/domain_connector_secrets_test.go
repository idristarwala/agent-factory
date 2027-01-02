package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const testMasterKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func connectedDomain(id string) model.Domain {
	return model.Domain{
		ID: id, Goal: "keep",
		ActionTargets: []model.ActionTarget{{Name: "crm-" + id, Kind: "http", URL: "https://crm.example", Token: "plain-token", Headers: map[string]string{"X-Key": "plain-header"}}},
		MCP:           []model.MCPServer{{Name: "tools", Transport: "http", URL: "https://mcp.example", Headers: map[string]string{"X-Mcp": "plain-mcp"}}},
	}
}

func assertVaulted(t *testing.T, st *store.Store, id string) {
	t.Helper()
	body, err := st.Get("domain", id)
	if err != nil || body == nil {
		t.Fatalf("domain %#v %v", body, err)
	}
	if text := fmt.Sprint(body); strings.Contains(text, "plain-") || !strings.Contains(text, "crm-"+id) || body["goal"] != "keep" {
		t.Fatalf("stored domain %s", text)
	}
	for _, want := range [][4]string{
		{"action_target", "crm-" + id, "token", "plain-token"},
		{"action_target", "crm-" + id, "header:X-Key", "plain-header"},
		{"mcp_header", id + "/tools", "header:X-Mcp", "plain-mcp"},
	} {
		if got, err := st.GetConnectorSecret(want[0], want[1], want[2]); err != nil || got != want[3] {
			t.Fatalf("%v: got %q %v", want[:3], got, err)
		}
	}
}

func TestActivationKeepsConnectorSecretsSealed(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", testMasterKey)
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("act-%d", time.Now().UnixNano())
		d := connectedDomain(id)
		if err := st.ActivateConfiguration(d, model.Lesson{ID: "l-" + id, DomainID: id}, model.Configuration{ID: "c-" + id, DomainID: id}); err != nil {
			t.Fatal(err)
		}
		assertVaulted(t, st, id)
		if d.ActionTargets[0].Token != "plain-token" || d.MCP[0].Headers["X-Mcp"] != "plain-mcp" {
			t.Fatal("activation cleared the caller's live credentials")
		}
		_ = st.Close()
	}
}

func TestOpenSealsConnectorSecretsLeftInDomains(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", testMasterKey)
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("left-%d", time.Now().UnixNano())
		tenants := []string{"", "tenant-" + id}
		for _, tenant := range tenants {
			if err := st.For(store.WithTenant(context.Background(), tenant)).Put("domain", id, connectedDomain(id)); err != nil {
				t.Fatal(err)
			}
		}
		// A sealed credential is newer than the copy in the record.
		rotated := "rotated-" + id
		newer := connectedDomain(rotated)
		if err := st.Put("domain", rotated, newer); err != nil {
			t.Fatal(err)
		}
		if err := st.PutConnectorSecret("action_target", "crm-"+rotated, "token", "new-token"); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		for _, tenant := range tenants {
			assertVaulted(t, st.For(store.WithTenant(context.Background(), tenant)), id)
		}
		if got, err := st.GetConnectorSecret("action_target", "crm-"+rotated, "token"); err != nil || got != "new-token" {
			t.Fatalf("rotated token became %q %v", got, err)
		}
		_ = st.Close()
	}
}

func TestOpenWithoutKeyKeepsCredentialsUsable(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "")
	t.Setenv("AGENT_FACTORY_KMS_KEY_ID", "")
	dsn := filepath.Join(t.TempDir(), "keyless.db")
	for range 2 {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if body, err := st.Get("domain", "old"); err != nil || (body != nil && !strings.Contains(fmt.Sprint(body), "plain-token")) {
			t.Fatalf("credential lost with nowhere to keep it: %#v %v", body, err)
		}
		if err := st.Put("domain", "old", connectedDomain("old")); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}
