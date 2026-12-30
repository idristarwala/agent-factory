package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) persistLoadedMCPSecrets(domainID string, servers []domains.MCPServer) error {
	if f.Store == nil {
		return nil
	}
	for _, item := range servers {
		name := domainID + "/" + item.Name
		if strings.TrimSpace(item.Token) != "" {
			if err := f.Store.PutConnectorSecret("mcp_token", name, "token", item.Token); err != nil {
				return err
			}
		}
		for key, value := range item.Headers {
			if strings.TrimSpace(value) == "" {
				continue
			}
			if err := f.Store.PutConnectorSecret("mcp_header", name, "header:"+key, value); err != nil {
				return err
			}
		}
		if item.OAuth != nil && strings.TrimSpace(item.OAuth.RefreshToken) != "" {
			if err := f.Store.PutConnectorSecret("mcp_oauth", name, "refresh_token", item.OAuth.RefreshToken); err != nil {
				return err
			}
		}
		if item.OAuth != nil && strings.TrimSpace(item.OAuth.ClientSecret) != "" {
			if err := f.Store.PutConnectorSecret("mcp_oauth", name, "client_secret", item.OAuth.ClientSecret); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *Factory) persistDomainSecrets(d *model.Domain) error {
	if d == nil || f.Store == nil {
		return nil
	}
	for i := range d.ActionTargets {
		item := &d.ActionTargets[i]
		if strings.TrimSpace(item.Token) != "" {
			if err := f.Store.PutConnectorSecret("action_target", item.Name, "token", item.Token); err != nil {
				return err
			}
			item.Token = ""
		}
		for key, value := range item.Headers {
			if strings.TrimSpace(value) == "" {
				continue
			}
			if err := f.Store.PutConnectorSecret("action_target", item.Name, "header:"+key, value); err != nil {
				return err
			}
		}
		if len(item.Headers) > 0 {
			item.Headers = nil
		}
	}
	for i := range d.MCP {
		item := &d.MCP[i]
		name := d.ID + "/" + item.Name
		for key, value := range item.Headers {
			if strings.TrimSpace(value) == "" {
				continue
			}
			if err := f.Store.PutConnectorSecret("mcp_header", name, "header:"+key, value); err != nil {
				return err
			}
		}
		if len(item.Headers) > 0 {
			item.Headers = nil
		}
		if item.OAuth != nil && strings.TrimSpace(item.OAuth.RefreshTokenEnv) == "" {
			// Refresh tokens obtained interactively live in the vault, not domain JSON.
		}
	}
	return nil
}

func (f *Factory) rehydrateDomainSecrets(d *model.Domain) error {
	if d == nil || f.Store == nil {
		return nil
	}
	for i := range d.ActionTargets {
		item := &d.ActionTargets[i]
		if item.Token == "" {
			token, err := f.Store.GetConnectorSecret("action_target", item.Name, "token")
			if err != nil {
				return err
			}
			item.Token = token
		}
		if item.Headers == nil {
			item.Headers = map[string]string{}
		}
		secrets, err := f.Store.ListConnectorSecrets()
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			if secret.Kind != "action_target" || secret.Name != item.Name || !strings.HasPrefix(secret.Field, "header:") {
				continue
			}
			plain, err := f.Store.GetConnectorSecret(secret.Kind, secret.Name, secret.Field)
			if err != nil {
				return err
			}
			item.Headers[strings.TrimPrefix(secret.Field, "header:")] = plain
		}
		if len(item.Headers) == 0 {
			item.Headers = nil
		}
	}
	for i := range d.MCP {
		item := &d.MCP[i]
		name := d.ID + "/" + item.Name
		if item.Headers == nil {
			item.Headers = map[string]string{}
		}
		secrets, err := f.Store.ListConnectorSecrets()
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			if secret.Kind != "mcp_header" || secret.Name != name || !strings.HasPrefix(secret.Field, "header:") {
				continue
			}
			plain, err := f.Store.GetConnectorSecret(secret.Kind, secret.Name, secret.Field)
			if err != nil {
				return err
			}
			item.Headers[strings.TrimPrefix(secret.Field, "header:")] = plain
		}
		if len(item.Headers) == 0 {
			item.Headers = nil
		}
	}
	return nil
}

func (f *Factory) persistOAuthTokens(domainID, server string, client *mcp.Client) error {
	if f.Store == nil || client == nil {
		return nil
	}
	access, refresh, expiry := client.ExportOAuthTokens()
	name := domainID + "/" + server
	if access != "" {
		if err := f.Store.PutConnectorSecret("mcp_oauth", name, "access_token", access); err != nil {
			return err
		}
	}
	if refresh != "" {
		if err := f.Store.PutConnectorSecret("mcp_oauth", name, "refresh_token", refresh); err != nil {
			return err
		}
	}
	if !expiry.IsZero() {
		if err := f.Store.PutConnectorSecret("mcp_oauth", name, "expiry", expiry.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) restoreOAuthTokens(domainID, server string, client *mcp.Client) error {
	if f.Store == nil || client == nil {
		return nil
	}
	name := domainID + "/" + server
	access, err := f.Store.GetConnectorSecret("mcp_oauth", name, "access_token")
	if err != nil {
		return err
	}
	refresh, err := f.Store.GetConnectorSecret("mcp_oauth", name, "refresh_token")
	if err != nil {
		return err
	}
	rawExpiry, err := f.Store.GetConnectorSecret("mcp_oauth", name, "expiry")
	if err != nil {
		return err
	}
	var expiry time.Time
	if rawExpiry != "" {
		expiry, _ = time.Parse(time.RFC3339Nano, rawExpiry)
	}
	if access != "" || refresh != "" {
		client.ImportOAuthTokens(access, refresh, expiry)
	}
	client.OnOAuthToken = func(access, refresh string, expiry time.Time) {
		_ = f.persistOAuthTokens(domainID, server, client)
	}
	return nil
}

func stripSecretsFromDomainJSON(raw []byte) ([]byte, error) {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return raw, err
	}
	stripTargetSecrets(body["action_targets"])
	stripMCPSecrets(body["mcp"])
	return json.Marshal(body)
}

func stripTargetSecrets(raw any) {
	items, _ := raw.([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		delete(m, "token")
		delete(m, "headers")
	}
}

func stripMCPSecrets(raw any) {
	items, _ := raw.([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		delete(m, "headers")
		if oauth, ok := m["oauth"].(map[string]any); ok {
			delete(oauth, "refresh_token")
			delete(oauth, "client_secret")
		}
	}
}

func (f *Factory) assertNoPlaintextConnectorSecrets() error {
	if f.Store == nil {
		return nil
	}
	rows, err := f.Store.ListConnectorSecrets()
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Ciphertext != "" && !strings.HasPrefix(row.Ciphertext, "enc:") {
			return fmt.Errorf("connector secret %s/%s/%s is stored in plaintext", row.Kind, row.Name, row.Field)
		}
	}
	return nil
}
