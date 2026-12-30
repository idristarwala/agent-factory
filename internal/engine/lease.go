package engine

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

func (f *Factory) resolveLeaseCredential(provider string, scopes []string) (secrets.Credential, error) {
	_ = scopes
	key := "AGENT_FACTORY_CONNECTOR_" + strings.ToUpper(strings.ReplaceAll(provider, "-", "_")) + "_ACCESS_TOKEN"
	if token := strings.TrimSpace(os.Getenv(key)); token != "" {
		return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
	}
	if f != nil && f.oauthMu != nil {
		f.oauthMu.Lock()
		client := f.oauthClients[provider]
		f.oauthMu.Unlock()
		if client != nil {
			token, err := client.AccessToken()
			if err == nil && token != "" {
				return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
			}
		}
	}
	return secrets.Credential{}, fmt.Errorf("no access token is available for %s", provider)
}

func (f *Factory) ensureBroker() *secrets.TokenBroker {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.broker != nil {
		return f.broker
	}
	broker, err := secrets.StartBroker(f.resolveLeaseCredential)
	if err != nil {
		return nil
	}
	f.broker = broker
	return broker
}

func (f *Factory) attachMCPLease(d model.Domain, server domains.MCPServer, client *mcp.Client) {
	if client == nil {
		return
	}
	client.CommandPolicy = commandPolicyFromDomain(d)
	broker := f.ensureBroker()
	if broker == nil {
		return
	}
	provider := first(server.Name, "mcp")
	scopes := []string{"tools"}
	if server.OAuth != nil && len(server.OAuth.Scopes) > 0 {
		scopes = append([]string{}, server.OAuth.Scopes...)
	}
	id, token, err := broker.Mint(provider, scopes, 15*time.Minute)
	if err != nil {
		return
	}
	drop := []string{}
	if server.TokenEnv != "" {
		drop = append(drop, server.TokenEnv)
	}
	if server.OAuth != nil {
		drop = append(drop, server.OAuth.RefreshTokenEnv, server.OAuth.ClientSecretEnv, server.OAuth.ClientIDEnv)
	}
	client.Env = secrets.SanitizeEnv(os.Environ(), broker.URL(), token, provider, drop)
	client.Broker = broker
	client.LeaseID = id
}

func commandPolicyFromDomain(d model.Domain) confine.CommandPolicy {
	out := confine.CommandPolicy{Default: d.CommandPolicy.Default}
	for _, rule := range d.CommandPolicy.Rules {
		out.Rules = append(out.Rules, confine.CommandRule{Pattern: rule.Pattern, Action: rule.Action})
	}
	return out
}
