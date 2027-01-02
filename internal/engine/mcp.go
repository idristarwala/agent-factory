package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
)

const defaultMaxToolSteps = 15

func mcpServersFrom(in []domains.MCPServer) []model.MCPServer {
	out := make([]model.MCPServer, 0, len(in))
	for _, item := range in {
		server := model.MCPServer{
			Name: item.Name, Transport: item.Transport, Command: item.Command,
			Args: append([]string{}, item.Args...), URL: item.URL,
			ReadOnlyTools: append([]string{}, item.ReadOnlyTools...),
			TokenEnv:      item.TokenEnv, Headers: item.Headers, HeadersEnv: item.HeadersEnv,
			Env: copyStringMap(item.Env), InheritEnv: item.InheritEnv,
		}
		if item.OAuth != nil {
			server.OAuth = &model.MCPOAuth{
				TokenURL: item.OAuth.TokenURL, AuthorizationURL: item.OAuth.AuthorizationURL, RedirectURL: item.OAuth.RedirectURL,
				ResourceMetadataURL: item.OAuth.ResourceMetadataURL, GrantType: item.OAuth.GrantType,
				ClientID: item.OAuth.ClientID, ClientIDEnv: item.OAuth.ClientIDEnv,
				ClientSecretEnv: item.OAuth.ClientSecretEnv, RefreshTokenEnv: item.OAuth.RefreshTokenEnv,
				Scopes: append([]string{}, item.OAuth.Scopes...), Audience: item.OAuth.Audience, Resource: item.OAuth.Resource,
			}
		}
		out = append(out, server)
	}
	return out
}

func (f *Factory) closeMCP() {
	f.mcpMu.Lock()
	defer f.mcpMu.Unlock()
	for id, sess := range f.mcpSess {
		if sess == nil {
			continue
		}
		for _, client := range sess.clients {
			_ = client.Close()
		}
		delete(f.mcpSess, id)
	}
}

func (f *Factory) connectDomainMCP(d model.Domain) error {
	if len(d.MCP) == 0 {
		return nil
	}
	_, err := f.ensureMCP(d)
	return err
}

func (f *Factory) ensureMCP(d model.Domain) (*mcpSession, error) {
	f.mcpMu.Lock()
	if sess := f.mcpSess[f.mapKey(d.ID)]; sess != nil {
		f.mcpMu.Unlock()
		return sess, nil
	}
	f.mcpMu.Unlock()

	loaded := f.loadedDomain(d.ID)
	if loaded.ID == "" {
		loaded = LoadedDomain{
			ID: d.ID, MCP: nil, Dir: d.DomainDir, MaxToolSteps: d.MaxToolSteps, MaxTurns: d.MaxTurns,
			MCPReadOnly: d.MCPReadOnly, MutatingTools: d.MutatingTools, ReadOnlyTools: d.ReadOnlyTools,
			ToolTimeoutSeconds: d.ToolTimeoutSeconds, OperatorLoaded: d.DomainDir != "",
		}
		for _, item := range d.MCP {
			loaded.MCP = append(loaded.MCP, mcpServerFromModel(item))
		}
	}
	servers := loaded.MCP
	if len(servers) == 0 {
		for _, item := range d.MCP {
			servers = append(servers, mcpServerFromModel(item))
		}
	}
	if len(servers) == 0 {
		return nil, nil
	}
	timeout := toolTimeout(d, loaded)
	dir := first(loaded.Dir, d.DomainDir)
	sess := &mcpSession{}
	ctx := f.domainContext(d.ID)
	for _, server := range servers {
		transport := server.Transport
		if transport == "" {
			if server.URL != "" {
				transport = "http"
			} else {
				transport = "stdio"
			}
		}
		client, err := mcpClientFromServer(server, timeout, dir, f.EgressPolicy(), !loaded.OperatorLoaded)
		if err != nil {
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp server %s: %w", first(server.Name, transport), err)
		}
		if token, err := f.Store.GetConnectorSecret("mcp_token", d.ID+"/"+server.Name, "token"); err == nil && token != "" && client.Token == "" {
			client.Token = token
		}
		f.attachStoredOAuth(d.ID, server.Name, client)
		if err := f.restoreOAuthTokens(d.ID, server.Name, client); err != nil {
			return nil, err
		}
		f.attachMCPLease(d, server, client)
		if err := client.Connect(ctx); err != nil {
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp server %s: %w", first(server.Name, transport), err)
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			_ = client.Close()
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp tools/list %s: %w", first(server.Name, transport), err)
		}
		sess.clients = append(sess.clients, client)
		for _, tool := range tools {
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			sess.tools = append(sess.tools, registeredTool{
				Server: server.Name, Name: tool.Name, Description: tool.Description,
				InputSchema: schema, ReadOnly: operatorMarkedReadOnly(server, tool.Name, d, loaded), Client: client,
			})
		}
	}
	f.mcpMu.Lock()
	if existing := f.mcpSess[f.mapKey(d.ID)]; existing != nil {
		f.mcpMu.Unlock()
		for _, client := range sess.clients {
			_ = client.Close()
		}
		return existing, nil
	}
	f.mcpSess[f.mapKey(d.ID)] = sess
	f.mcpMu.Unlock()
	f.event("mcp_connect", map[string]any{"domain_id": d.ID, "servers": len(sess.clients), "tools": len(sess.tools)})
	return sess, nil
}

func (f *Factory) domainTools(d model.Domain) ([]registeredTool, error) {
	if runtime, err := f.runtimeDomain(d); err == nil {
		d = runtime
	}
	httpTools := f.pinnedHTTPTools(d)
	if len(d.MCP) == 0 && len(f.loadedDomain(d.ID).MCP) == 0 {
		return namespaceCollidingTools(httpTools), nil
	}
	sess, err := f.ensureMCP(d)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return namespaceCollidingTools(httpTools), nil
	}
	if err := f.refreshMCPTools(d, sess); err != nil {
		return nil, err
	}
	return namespaceCollidingTools(append(append([]registeredTool{}, sess.tools...), httpTools...)), nil
}

func (f *Factory) refreshMCPTools(d model.Domain, sess *mcpSession) error {
	if sess == nil {
		return nil
	}
	dirty := false
	for _, client := range sess.clients {
		if client != nil && client.ToolsChanged() {
			dirty = true
			break
		}
	}
	if !dirty {
		return nil
	}
	loaded := f.loadedDomain(d.ID)
	timeout := toolTimeout(d, loaded)
	ctx, cancel := context.WithTimeout(f.domainContext(d.ID), timeout)
	defer cancel()
	var refreshed []registeredTool
	servers := loaded.MCP
	if len(servers) == 0 {
		for _, item := range d.MCP {
			servers = append(servers, mcpServerFromModel(item))
		}
	}
	for i, client := range sess.clients {
		if client == nil {
			continue
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			return err
		}
		client.ClearToolsChanged()
		var server domains.MCPServer
		if i < len(servers) {
			server = servers[i]
		}
		for _, tool := range tools {
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			refreshed = append(refreshed, registeredTool{
				Server: server.Name, Name: tool.Name, Description: tool.Description,
				InputSchema: schema, ReadOnly: operatorMarkedReadOnly(server, tool.Name, d, loaded), Client: client,
			})
		}
	}
	f.mcpMu.Lock()
	sess.tools = refreshed
	f.mcpMu.Unlock()
	f.event("mcp_tools_refreshed", map[string]any{"domain_id": d.ID, "tools": len(refreshed)})
	return nil
}

func namespaceCollidingTools(tools []registeredTool) []registeredTool {
	counts := map[string]int{}
	for _, tool := range tools {
		counts[tool.Name]++
	}
	out := make([]registeredTool, len(tools))
	for i, tool := range tools {
		if tool.OriginalName == "" {
			tool.OriginalName = tool.Name
		}
		if counts[tool.OriginalName] > 1 && tool.Server != "" {
			tool.Name = tool.Server + "__" + tool.OriginalName
		}
		out[i] = tool
	}
	return out
}

func mcpServerFromModel(item model.MCPServer) domains.MCPServer {
	server := domains.MCPServer{
		Name: item.Name, Transport: item.Transport, Command: item.Command, Args: item.Args, URL: item.URL,
		ReadOnlyTools: append([]string{}, item.ReadOnlyTools...),
		TokenEnv:      item.TokenEnv, Headers: item.Headers, HeadersEnv: item.HeadersEnv,
		Env: copyStringMap(item.Env), InheritEnv: item.InheritEnv,
	}
	if item.OAuth != nil {
		server.OAuth = &domains.MCPOAuth{
			TokenURL: item.OAuth.TokenURL, AuthorizationURL: item.OAuth.AuthorizationURL, RedirectURL: item.OAuth.RedirectURL,
			ResourceMetadataURL: item.OAuth.ResourceMetadataURL, GrantType: item.OAuth.GrantType,
			ClientID: item.OAuth.ClientID, ClientIDEnv: item.OAuth.ClientIDEnv,
			ClientSecretEnv: item.OAuth.ClientSecretEnv, RefreshTokenEnv: item.OAuth.RefreshTokenEnv,
			Scopes: append([]string{}, item.OAuth.Scopes...), Audience: item.OAuth.Audience, Resource: item.OAuth.Resource,
		}
	}
	return server
}

func mcpClientFromServer(server domains.MCPServer, timeout time.Duration, dir string, policy egress.Policy, restrictEnv bool) (*mcp.Client, error) {
	transport := server.Transport
	if transport == "" {
		if server.URL != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	if restrictEnv && server.InheritEnv {
		return nil, fmt.Errorf("HTTP-loaded MCP servers cannot set inherit_env")
	}
	env, err := mcp.ResolveDeclaredEnv(server.Env, restrictEnv, nil)
	if err != nil {
		return nil, err
	}
	client := &mcp.Client{
		Transport: transport, Command: server.Argv(), URL: server.URL, Timeout: timeout, Dir: dir,
		Egress: policy, Headers: server.Headers, HeadersEnv: server.HeadersEnv,
		Token: server.Token, TokenEnv: server.TokenEnv, RestrictEnv: restrictEnv,
		Env: env, InheritEnv: server.InheritEnv,
	}
	if server.OAuth != nil {
		client.OAuth = &mcp.OAuthConfig{
			TokenURL: server.OAuth.TokenURL, AuthorizationURL: server.OAuth.AuthorizationURL, RedirectURL: server.OAuth.RedirectURL,
			ResourceMetadataURL: server.OAuth.ResourceMetadataURL, GrantType: server.OAuth.GrantType,
			ClientID: server.OAuth.ClientID, ClientSecret: server.OAuth.ClientSecret,
			ClientIDEnv: server.OAuth.ClientIDEnv, ClientSecretEnv: server.OAuth.ClientSecretEnv,
			RefreshToken: server.OAuth.RefreshToken, RefreshTokenEnv: server.OAuth.RefreshTokenEnv,
			Scopes: append([]string{}, server.OAuth.Scopes...), Audience: server.OAuth.Audience, Resource: server.OAuth.Resource,
		}
	}
	return client, nil
}

func operatorMarkedReadOnly(server domains.MCPServer, name string, d model.Domain, loaded LoadedDomain) bool {
	if contains(envList("AGENT_FACTORY_READ_ONLY_TOOLS"), name) {
		return true
	}
	if !loaded.OperatorLoaded {
		return false
	}
	if contains(server.ReadOnlyTools, name) || contains(loaded.ReadOnlyTools, name) || contains(d.ReadOnlyTools, name) {
		return true
	}
	return false
}

func refuseHTTPStdioMCP(servers []domains.MCPServer) error {
	allow := envList("AGENT_FACTORY_MCP_COMMAND_ALLOWLIST")
	for _, server := range servers {
		if !server.Stdio() || strings.TrimSpace(server.Command) == "" {
			continue
		}
		if commandAllowlisted(server.Command, allow) {
			continue
		}
		return fmt.Errorf("HTTP API cannot choose a stdio MCP command")
	}
	for _, server := range servers {
		if strings.TrimSpace(server.Token) != "" {
			return fmt.Errorf("HTTP API cannot embed an MCP bearer token; use token_env")
		}
		if server.OAuth != nil && (strings.TrimSpace(server.OAuth.ClientSecret) != "" || strings.TrimSpace(server.OAuth.RefreshToken) != "") {
			return fmt.Errorf("HTTP API cannot embed MCP OAuth secrets; use client_secret_env")
		}
	}
	return nil
}

func commandAllowlisted(command string, allow []string) bool {
	command = strings.TrimSpace(command)
	argv0 := command
	if fields := strings.Fields(command); len(fields) > 0 {
		argv0 = fields[0]
	}
	for _, item := range allow {
		if item == command || item == argv0 {
			return true
		}
	}
	return false
}

func envList(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func toolTimeout(d model.Domain, loaded LoadedDomain) time.Duration {
	seconds := d.ToolTimeoutSeconds
	if seconds <= 0 {
		seconds = loaded.ToolTimeoutSeconds
	}
	if seconds <= 0 {
		if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TOOL_TIMEOUT")); v != "" {
			if parsed, err := time.ParseDuration(v); err == nil && parsed > 0 {
				return parsed
			}
		}
		return mcp.DefaultCallTimeout
	}
	return time.Duration(seconds * float64(time.Second))
}
