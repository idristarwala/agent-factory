package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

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
		view := f.Store.For(store.WithTenant(context.Background(), tenant))
		token, err := view.GetConnectorSecret("mcp_oauth", domain+"/"+provider, "access_token")
		if err != nil {
			return secrets.Credential{}, err
		}
		if token != "" {
			return secrets.Credential{AccessToken: token, TokenType: "Bearer", ExpiresIn: 300}, nil
		}
	}
	return secrets.Credential{}, fmt.Errorf("no access token is available for %s", provider)
}

// leaseEnvToken returns a process env connector token. The unscoped
// AGENT_FACTORY_CONNECTOR_<PROVIDER>_ACCESS_TOKEN is only used for the default
// tenant. Other tenants need AGENT_FACTORY_CONNECTOR_<TENANT>_<PROVIDER>_ACCESS_TOKEN.
func leaseEnvToken(tenant, provider string) string {
	prov := envTokenPart(provider)
	if prov == "" {
		return ""
	}
	if tenant == "" {
		return strings.TrimSpace(os.Getenv("AGENT_FACTORY_CONNECTOR_" + prov + "_ACCESS_TOKEN"))
	}
	ten := envTokenPart(tenant)
	if ten == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("AGENT_FACTORY_CONNECTOR_" + ten + "_" + prov + "_ACCESS_TOKEN"))
}

func envTokenPart(value string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(value)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	return strings.Trim(b.String(), "_")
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
