package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (f *Factory) resolveLeaseCredential(provider, tenant, domain string, scopes []string) (secrets.Credential, error) {
	_ = scopes
	provider = strings.TrimSpace(provider)
	tenant = strings.TrimSpace(tenant)
	domain = strings.TrimSpace(domain)
	if token := leaseEnvToken(tenant, provider); token != "" {
		return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
	}
	if f != nil && f.oauthMu != nil {
		f.oauthMu.Lock()
		var client *mcp.Client
		if f.oauthClients != nil {
			client = f.oauthClients[oauthClientKey(tenant, domain, provider)]
		}
		f.oauthMu.Unlock()
		if client != nil {
			token, err := client.AccessToken()
			if err != nil {
				return secrets.Credential{}, err
			}
			if token != "" {
				return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
			}
		}
	}
	if f != nil && f.Store != nil && domain != "" && provider != "" {
		token, err := f.storedLeaseAccessToken(tenant, domain, provider)
		if err != nil {
			return secrets.Credential{}, err
		}
		if token != "" {
			return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
		}
	}
	return secrets.Credential{}, fmt.Errorf("no access token is available for %s", provider)
}

// leaseEnvToken returns the process env connector token for the default tenant
// only. Non-default tenants use connector_secrets so env names cannot collide.
func leaseEnvToken(tenant, provider string) string {
	if strings.TrimSpace(tenant) != "" {
		return ""
	}
	prov := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(provider), "-", "_"))
	if prov == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("AGENT_FACTORY_CONNECTOR_" + prov + "_ACCESS_TOKEN"))
}

func (f *Factory) storedLeaseAccessToken(tenant, domain, provider string) (string, error) {
	view := f
	if f.Store != nil {
		view = f.WithTenant(store.WithTenant(context.Background(), tenant))
	}
	if view == nil || view.Store == nil {
		return "", nil
	}
	name := domain + "/" + provider
	access, err := view.Store.GetConnectorSecret("mcp_oauth", name, "access_token")
	if err != nil {
		return "", err
	}
	refresh, err := view.Store.GetConnectorSecret("mcp_oauth", name, "refresh_token")
	if err != nil {
		return "", err
	}
	rawExpiry, err := view.Store.GetConnectorSecret("mcp_oauth", name, "expiry")
	if err != nil {
		return "", err
	}
	var expiry time.Time
	if rawExpiry != "" {
		expiry, _ = time.Parse(time.RFC3339Nano, rawExpiry)
	}
	expired := !expiry.IsZero() && !time.Now().Before(expiry)
	if access != "" && !expired {
		return access, nil
	}
	if access == "" && refresh == "" {
		return "", nil
	}
	token, refreshErr := view.refreshStoredOAuthToken(domain, provider)
	if refreshErr == nil && token != "" {
		return token, nil
	}
	if expired {
		if refreshErr != nil {
			return "", refreshErr
		}
		return "", fmt.Errorf("stored access token for %s has expired", provider)
	}
	if refreshErr != nil {
		return "", refreshErr
	}
	return "", nil
}

func (f *Factory) refreshStoredOAuthToken(domainID, server string) (string, error) {
	client, err := f.leaseOAuthClient(domainID, server)
	if err != nil {
		return "", err
	}
	if err := f.restoreOAuthTokens(domainID, server, client); err != nil {
		return "", err
	}
	return client.AccessToken()
}

func (f *Factory) leaseOAuthClient(domainID, server string) (*mcp.Client, error) {
	tenant := ""
	if f.Store != nil {
		tenant = f.Store.CurrentTenant()
	}
	key := oauthClientKey(tenant, domainID, server)
	if f.oauthMu != nil {
		f.oauthMu.Lock()
		if f.oauthClients != nil {
			if existing := f.oauthClients[key]; existing != nil {
				f.oauthMu.Unlock()
				return existing, nil
			}
		}
		f.oauthMu.Unlock()
	}
	loaded := f.loadedDomain(domainID)
	servers := loaded.MCP
	if len(servers) == 0 {
		if raw, err := f.Store.Get("domain", domainID); err == nil && raw != nil {
			if d, decErr := decode[model.Domain](raw); decErr == nil {
				for _, item := range d.MCP {
					servers = append(servers, mcpServerFromModel(item))
				}
			}
		}
	}
	for _, item := range servers {
		if item.Name != server || item.OAuth == nil {
			continue
		}
		client, err := mcpClientFromServer(item, toolTimeout(model.Domain{ID: domainID}, loaded), first(loaded.Dir, ""), f.EgressPolicy(), !loaded.OperatorLoaded)
		if err != nil {
			return nil, err
		}
		if f.oauthMu != nil {
			f.oauthMu.Lock()
			if f.oauthClients == nil {
				f.oauthClients = map[string]*mcp.Client{}
			}
			f.oauthClients[key] = client
			f.oauthMu.Unlock()
		}
		return client, nil
	}
	return nil, fmt.Errorf("oauth client for %s/%s is not available", domainID, server)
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
	client.OnCommandDecision = func(decision confine.CommandDecision) {
		f.event("mcp_command_policy", map[string]any{
			"domain_id": d.ID, "server": server.Name, "action": decision.Action,
			"commands": decision.Commands, "reason": decision.Reason,
		})
	}
	broker := f.ensureBroker()
	if broker == nil {
		return
	}
	provider := first(server.Name, "mcp")
	scopes := []string{"tools"}
	if server.OAuth != nil && len(server.OAuth.Scopes) > 0 {
		scopes = append([]string{}, server.OAuth.Scopes...)
	}
	tenant := ""
	if f.Store != nil {
		tenant = f.Store.CurrentTenant()
	}
	id, token, err := broker.MintFor(provider, tenant, d.ID, scopes, 15*time.Minute)
	if err != nil {
		return
	}
	client.Broker = broker
	client.LeaseID = id
	client.LeaseToken = token
	client.LeaseProvider = provider
	client.DropEnv = mcpConnectorEnvNames(server)
}

func mcpConnectorEnvNames(server domains.MCPServer) []string {
	out := []string{}
	if name := strings.TrimSpace(server.TokenEnv); name != "" {
		out = append(out, name)
	}
	if server.OAuth != nil {
		for _, name := range []string{server.OAuth.RefreshTokenEnv, server.OAuth.ClientSecretEnv, server.OAuth.ClientIDEnv} {
			if strings.TrimSpace(name) != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func commandPolicyFromDomain(d model.Domain) confine.CommandPolicy {
	out := confine.CommandPolicy{Default: d.CommandPolicy.Default}
	for _, rule := range d.CommandPolicy.Rules {
		out.Rules = append(out.Rules, confine.CommandRule{Pattern: rule.Pattern, Action: rule.Action})
	}
	return out
}
