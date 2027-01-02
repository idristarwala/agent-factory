package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const (
	toolListMCPResources = "list_mcp_resources"
	toolReadMCPResource  = "read_mcp_resource"
)

func (f *Factory) mcpResourceTools(d model.Domain) []registeredTool {
	if len(d.MCP) == 0 && len(f.loadedDomain(d.ID).MCP) == 0 {
		return nil
	}
	sess, err := f.ensureMCP(d)
	if err != nil || sess == nil {
		return nil
	}
	_ = f.refreshMCPResources(f.domainContext(d.ID), d, sess)
	return []registeredTool{
		builtinTool(toolListMCPResources, "List MCP resources advertised by connected servers.", map[string]any{
			"type": "object", "properties": map[string]any{
				"server": map[string]any{"type": "string"},
			},
		}),
		builtinTool(toolReadMCPResource, "Read one MCP resource by URI.", map[string]any{
			"type": "object", "properties": map[string]any{
				"server": map[string]any{"type": "string"},
				"uri":    map[string]any{"type": "string"},
			}, "required": []any{"uri"},
		}),
	}
}

func (f *Factory) refreshMCPResources(ctx context.Context, d model.Domain, sess *mcpSession) error {
	if sess == nil {
		return nil
	}
	timeout := toolTimeout(d, f.loadedDomain(d.ID))
	ctx, cancel := context.WithTimeout(obs.Detach(ctx), timeout)
	defer cancel()
	f.mcpMu.Lock()
	if sess.advertised == nil {
		sess.advertised = map[*mcp.Client]map[string]bool{}
	}
	clients := append([]*mcp.Client{}, sess.clients...)
	f.mcpMu.Unlock()
	for _, client := range clients {
		if client == nil {
			continue
		}
		f.mcpMu.Lock()
		_, listed := sess.advertised[client]
		f.mcpMu.Unlock()
		if listed && !client.ResourcesChanged() {
			continue
		}
		resources, err := client.ListResources(ctx)
		if err != nil {
			if mcp.IsMethodNotFound(err) || !client.SupportsResources() {
				f.mcpMu.Lock()
				if sess.advertised == nil {
					sess.advertised = map[*mcp.Client]map[string]bool{}
				}
				sess.advertised[client] = map[string]bool{}
				f.mcpMu.Unlock()
				client.ClearResourcesChanged()
			}
			continue
		}
		allowed := map[string]bool{}
		for _, resource := range resources {
			allowed[resource.URI] = true
			_ = client.SubscribeResource(ctx, resource.URI)
		}
		f.mcpMu.Lock()
		if sess.advertised == nil {
			sess.advertised = map[*mcp.Client]map[string]bool{}
		}
		sess.advertised[client] = allowed
		f.mcpMu.Unlock()
		client.ClearResourcesChanged()
	}
	return nil
}

func (f *Factory) handleMCPResourceTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, bool, error) {
	if name != toolListMCPResources && name != toolReadMCPResource {
		return nil, false, nil
	}
	sess, err := f.ensureMCP(d)
	if err != nil {
		return nil, true, err
	}
	if sess == nil {
		return nil, true, fmt.Errorf("no MCP servers are connected")
	}
	_ = f.refreshMCPResources(ctx, d, sess)
	server := strings.TrimSpace(fmt.Sprint(args["server"]))
	timeout := toolTimeout(d, f.loadedDomain(d.ID))
	ctx, cancel := context.WithTimeout(obs.Detach(ctx), timeout)
	defer cancel()
	if name == toolListMCPResources {
		var listed []map[string]any
		for i, client := range sess.clients {
			if client == nil {
				continue
			}
			serverName := mcpServerName(d, f.loadedDomain(d.ID), i)
			if server != "" && server != "<nil>" && server != serverName {
				continue
			}
			resources, listErr := client.ListResources(ctx)
			if listErr != nil {
				if mcp.IsMethodNotFound(listErr) || !client.SupportsResources() {
					continue
				}
				return nil, true, listErr
			}
			for _, resource := range resources {
				listed = append(listed, map[string]any{
					"server": serverName, "uri": resource.URI, "name": resource.Name,
					"description": resource.Description, "mime_type": resource.MIMEType,
				})
			}
		}
		raw, _ := json.Marshal(untrusted.Scrub(listed))
		return string(raw), true, nil
	}
	uri := strings.TrimSpace(fmt.Sprint(args["uri"]))
	if uri == "" || uri == "<nil>" {
		return nil, true, fmt.Errorf("uri is required")
	}
	for i, client := range sess.clients {
		if client == nil {
			continue
		}
		serverName := mcpServerName(d, f.loadedDomain(d.ID), i)
		if server != "" && server != "<nil>" && server != serverName {
			continue
		}
		// An unknown list (nil) allows nothing.
		f.mcpMu.Lock()
		allowed := sess.advertised[client][uri]
		f.mcpMu.Unlock()
		if !allowed {
			if server != "" && server != "<nil>" {
				return nil, true, fmt.Errorf("resource %s is not advertised", uri)
			}
			continue
		}
		contents, readErr := client.ReadResource(ctx, uri)
		if readErr != nil {
			if server != "" && server != "<nil>" {
				return nil, true, readErr
			}
			continue
		}
		return untrusted.ScrubText(mcp.ResourceText(contents)), true, nil
	}
	return nil, true, fmt.Errorf("resource %s was not found", uri)
}

func mcpServerName(d model.Domain, loaded LoadedDomain, i int) string {
	if i < len(loaded.MCP) && loaded.MCP[i].Name != "" {
		return loaded.MCP[i].Name
	}
	if i < len(d.MCP) && d.MCP[i].Name != "" {
		return d.MCP[i].Name
	}
	return fmt.Sprintf("mcp-%d", i)
}

// StartMCPOAuth begins interactive OAuth 2.1 PKCE for one domain MCP server.
func (f *Factory) StartMCPOAuth(domainID, server, redirectURL string) (map[string]any, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	// A blank name picks the first server with OAuth. Its real name keys the
	// stored tokens.
	client, server, err := f.mcpOAuthClient(d, server)
	if err != nil {
		return nil, err
	}
	req, err := client.StartAuthorization(f.domainContext(domainID), redirectURL)
	if err != nil {
		return nil, err
	}
	f.oauthMu.Lock()
	if f.oauthPending == nil {
		f.oauthPending = map[string]mcpOAuthPending{}
	}
	f.pruneOAuthPendingLocked()
	tenant := ""
	if f.Store != nil {
		tenant = f.Store.CurrentTenant()
	}
	now := time.Now().UTC()
	if f.Clock != nil {
		now = f.Clock.Now()
	}
	f.oauthPending[req.State] = mcpOAuthPending{DomainID: domainID, Server: server, Tenant: tenant, Request: req, Client: client, CreatedAt: now}
	f.oauthMu.Unlock()
	return map[string]any{"authorization_url": req.URL, "state": req.State, "redirect_url": req.RedirectURL}, nil
}

// FinishMCPOAuth completes the authorization-code callback and stores tokens on the client.
func (f *Factory) FinishMCPOAuth(state, code string) (map[string]any, error) {
	f.oauthMu.Lock()
	f.pruneOAuthPendingLocked()
	pending, ok := f.oauthPending[state]
	if ok {
		delete(f.oauthPending, state)
	}
	f.oauthMu.Unlock()
	if !ok {
		return nil, f.refuse("oauth", "unknown or expired OAuth state")
	}
	if pending.Tenant != "" {
		f = f.WithTenant(store.WithTenant(f.baseContext(), pending.Tenant))
	}
	if err := pending.Client.CompleteAuthorization(f.domainContext(pending.DomainID), pending.Request, code); err != nil {
		return nil, err
	}
	if err := f.persistOAuthTokens(pending.DomainID, pending.Server, pending.Client); err != nil {
		return nil, err
	}
	f.oauthMu.Lock()
	if f.oauthClients == nil {
		f.oauthClients = map[string]*mcp.Client{}
	}
	f.oauthClients[oauthClientKey(pending.Tenant, pending.DomainID, pending.Server)] = pending.Client
	f.oauthMu.Unlock()
	f.event("mcp_oauth", map[string]any{"domain_id": pending.DomainID, "server": pending.Server})
	return map[string]any{"ok": true, "domain_id": pending.DomainID, "server": pending.Server}, nil
}

func (f *Factory) pruneOAuthPendingLocked() {
	now := time.Now().UTC()
	if f.Clock != nil {
		now = f.Clock.Now()
	}
	for state, pending := range f.oauthPending {
		if pending.CreatedAt.IsZero() || now.Sub(pending.CreatedAt) > oauthPendingTTL {
			delete(f.oauthPending, state)
		}
	}
	for len(f.oauthPending) > oauthPendingMax {
		var oldest string
		var oldestAt time.Time
		for state, pending := range f.oauthPending {
			if oldest == "" || pending.CreatedAt.Before(oldestAt) {
				oldest = state
				oldestAt = pending.CreatedAt
			}
		}
		if oldest == "" {
			break
		}
		delete(f.oauthPending, oldest)
	}
}

func oauthClientKey(tenant, domainID, server string) string {
	return tenant + "/" + domainID + "/" + server
}

func (f *Factory) attachStoredOAuth(domainID, server string, client *mcp.Client) {
	if client == nil {
		return
	}
	tenant := ""
	if f.Store != nil {
		tenant = f.Store.CurrentTenant()
	}
	f.oauthMu.Lock()
	stored := f.oauthClients[oauthClientKey(tenant, domainID, server)]
	f.oauthMu.Unlock()
	if stored == nil {
		return
	}
	cfg := stored.OAuthSnapshot()
	if cfg == nil {
		return
	}
	if client.OAuth == nil {
		client.OAuth = cfg
	} else if cfg.RefreshToken != "" {
		client.OAuth.RefreshToken = cfg.RefreshToken
		if cfg.TokenURL != "" {
			client.OAuth.TokenURL = cfg.TokenURL
		}
	}
}

func (f *Factory) mcpOAuthClient(d model.Domain, server string) (*mcp.Client, string, error) {
	loaded := f.mcpDomain(d)
	servers := loaded.MCP
	if len(servers) == 0 {
		for _, item := range d.MCP {
			servers = append(servers, mcpServerFromModel(item))
		}
	}
	for _, item := range servers {
		if server != "" && item.Name != server {
			continue
		}
		if item.OAuth == nil {
			continue
		}
		tenant := ""
		if f.Store != nil {
			tenant = f.Store.CurrentTenant()
		}
		key := oauthClientKey(tenant, d.ID, item.Name)
		f.oauthMu.Lock()
		if existing := f.oauthClients[key]; existing != nil {
			f.oauthMu.Unlock()
			return existing, item.Name, nil
		}
		f.oauthMu.Unlock()
		client, err := mcpClientFromServer(item, toolTimeout(d, loaded), first(loaded.Dir, d.DomainDir), f.EgressPolicy(), !loaded.OperatorLoaded)
		if err != nil {
			return nil, "", err
		}
		return client, item.Name, nil
	}
	return nil, "", f.refuse("oauth", "MCP server OAuth is not configured")
}
