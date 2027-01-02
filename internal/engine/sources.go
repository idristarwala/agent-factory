package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/source"
)

func sourceLookup(src source.Source, req source.Request) source.Lookup {
	if src == nil {
		return source.Lookup{Name: req.Fact, Status: model.EvidenceUnknown, Source: "unconfigured", Provenance: "unconfigured", Sensitivity: model.SensitivityInternal}
	}
	if ctx, ok := src.(source.ContextualSource); ok {
		return ctx.LookupRequest(req)
	}
	return src.Lookup(req.CaseID, req.Members, req.Fact)
}

func (f *Factory) lookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup {
	ctx, span := obs.Start(ctx, "source.lookup", obs.WithAttrs("agent_factory.source", req.Fact))
	defer span.End()
	req.Context = obs.Detach(ctx)
	lookup := f.guardSourceLookup(ctx, sourceLookup(src, req), req)
	span.Set("agent_factory.source.status", string(lookup.Status))
	return lookup
}

func refuseHTTPSources(raw []map[string]any, servers []domains.MCPServer) error {
	stdio := map[string]bool{}
	for _, server := range servers {
		if server.Stdio() {
			stdio[server.Name] = true
		}
	}
	for _, item := range raw {
		spec, err := source.ParseSpec(item)
		if err != nil {
			return err
		}
		if spec.Kind == source.KindSQL {
			return fmt.Errorf("HTTP API cannot configure SQL evidence sources")
		}
		if (spec.Kind == source.KindMCP || spec.Kind == source.KindMCPResource || spec.Kind == source.KindMCPPrompt) && stdio[spec.Server] {
			return fmt.Errorf("HTTP API cannot choose a stdio MCP command")
		}
		for _, header := range spec.Headers {
			for _, name := range source.EnvRefs(header) {
				if !source.AllowedSourceEnv(name) {
					return fmt.Errorf("HTTP API source headers may only expand AGENT_FACTORY_SOURCE_SECRET_* or AGENT_FACTORY_SOURCE_DSN_*")
				}
			}
		}
	}
	return nil
}

func refuseHTTPMCPEnv(servers []domains.MCPServer) error {
	check := func(name string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil
		}
		if source.AllowedSecretEnv(name) {
			return nil
		}
		return fmt.Errorf("HTTP API MCP token_env/client_secret_env/headers_env must use AGENT_FACTORY_SOURCE_SECRET_*")
	}
	for _, server := range servers {
		if err := check(server.TokenEnv); err != nil {
			return err
		}
		for _, envName := range server.HeadersEnv {
			if err := check(envName); err != nil {
				return err
			}
		}
		if server.OAuth != nil {
			if err := check(server.OAuth.ClientIDEnv); err != nil {
				return err
			}
			if err := check(server.OAuth.ClientSecretEnv); err != nil {
				return err
			}
			if err := check(server.OAuth.RefreshTokenEnv); err != nil {
				return err
			}
		}
		if server.InheritEnv {
			return fmt.Errorf("HTTP API MCP servers cannot set inherit_env")
		}
		for key, value := range server.Env {
			if mcp.RestrictedChildEnvName(key) {
				return fmt.Errorf("HTTP API MCP env %s is not allowed", strings.TrimSpace(key))
			}
			for _, secretName := range mcpSecretRefs(value) {
				if err := check(secretName); err != nil {
					return fmt.Errorf("HTTP API MCP env %s must use AGENT_FACTORY_SOURCE_SECRET_*", key)
				}
			}
		}
	}
	return nil
}

func mcpSecretRefs(value string) []string {
	value = strings.TrimSpace(value)
	const prefix = "${secret:"
	if !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, "}") {
		return nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(value, prefix), "}")
	if name == "" {
		return nil
	}
	return []string{name}
}

func refuseHTTPFallbackBaseURL(hops []model.FallbackHop) error {
	for _, hop := range hops {
		if strings.TrimSpace(hop.BaseURL) != "" {
			return fmt.Errorf("HTTP API cannot set fallback_chain base_url")
		}
	}
	return nil
}

func (f *Factory) bindDeclarativeSources(loaded *domains.Domain, fromHTTP bool) error {
	if loaded == nil {
		return nil
	}
	decl, err := source.NewDeclarativeFromRaw(loaded.Sources)
	if err != nil {
		return err
	}
	decl.Policy = f.EgressPolicy()
	decl.MCP = domainMCPCaller{factory: f, domainID: loaded.ID}
	f.mu.Lock()
	key := f.mapKey(loaded.ID)
	if prev := f.Declaratives[key]; prev != nil && !f.borrowed[prev] {
		_ = prev.Close()
	}
	if f.Declaratives == nil {
		f.Declaratives = map[string]*source.Declarative{}
	}
	f.Declaratives[key] = decl
	custom := f.CustomSources[key]
	f.Sources[key] = source.Bind(custom, decl)
	f.mu.Unlock()
	_ = fromHTTP
	return nil
}

func (f *Factory) closeDeclaratives() {
	f.mu.Lock()
	items := make([]*source.Declarative, 0, len(f.Declaratives))
	for _, item := range f.Declaratives {
		if !f.borrowed[item] {
			items = append(items, item)
		}
	}
	f.Declaratives = map[string]*source.Declarative{}
	f.mu.Unlock()
	for _, item := range items {
		_ = item.Close()
	}
}

type domainMCPCaller struct {
	factory  *Factory
	domainID string
}

func (c domainMCPCaller) CallReadOnly(ctx context.Context, server, tool string, args map[string]any) (any, error) {
	d, err := c.factory.getDomain(c.domainID)
	if err != nil {
		return nil, err
	}
	sess, err := c.factory.ensureMCP(d)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, fmt.Errorf("mcp server %s is not connected", server)
	}
	if err := c.factory.usableMCPTools(ctx, d, sess); err != nil {
		return nil, err
	}
	loaded := c.factory.loadedDomain(d.ID)
	for _, item := range c.factory.mcpTools(sess) {
		if item.Server != server {
			continue
		}
		name := item.OriginalName
		if name == "" {
			name = item.Name
		}
		if name != tool && item.Name != tool {
			continue
		}
		if !item.ReadOnly {
			return nil, fmt.Errorf("mcp source tool %s is not marked read_only", tool)
		}
		if item.Client == nil {
			return nil, fmt.Errorf("mcp tool %s has no client", tool)
		}
		ctx, cancel := context.WithTimeout(ctx, toolTimeout(d, loaded))
		defer cancel()
		return item.Client.CallTool(ctx, name, args)
	}
	if c.factory.mcpToolHeld(sess, server, tool) {
		return nil, fmt.Errorf("mcp tool %s/%s changed and waits for approval", server, tool)
	}
	return nil, fmt.Errorf("unknown mcp tool %s/%s", server, tool)
}

func (c domainMCPCaller) clientFor(server string) (*mcp.Client, model.Domain, LoadedDomain, error) {
	d, err := c.factory.getDomain(c.domainID)
	if err != nil {
		return nil, model.Domain{}, LoadedDomain{}, err
	}
	sess, err := c.factory.ensureMCP(d)
	if err != nil {
		return nil, d, LoadedDomain{}, err
	}
	if sess == nil {
		return nil, d, LoadedDomain{}, fmt.Errorf("mcp server %s is not connected", server)
	}
	loaded := c.factory.loadedDomain(d.ID)
	for i, item := range sess.servers {
		if item.Name == server {
			return sess.clients[i], d, loaded, nil
		}
	}
	if len(sess.clients) == 1 && sess.clients[0] != nil {
		return sess.clients[0], d, loaded, nil
	}
	return nil, d, loaded, fmt.Errorf("mcp server %s is not connected", server)
}

func (c domainMCPCaller) ReadResource(ctx context.Context, server, uri string) (any, error) {
	client, d, loaded, err := c.clientFor(server)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, toolTimeout(d, loaded))
	defer cancel()
	contents, err := client.ReadResource(ctx, uri)
	if err != nil {
		return nil, err
	}
	text := mcp.ResourceText(contents)
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var parsed any
	if json.Unmarshal([]byte(text), &parsed) == nil {
		return parsed, nil
	}
	return text, nil
}

func (c domainMCPCaller) GetPrompt(ctx context.Context, server, name string, args map[string]any) (any, error) {
	client, d, loaded, err := c.clientFor(server)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, toolTimeout(d, loaded))
	defer cancel()
	return client.GetPrompt(ctx, name, args)
}

func evidenceProvenance(ids []string, f *Factory) []map[string]any {
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		raw, _ := f.Store.Get("evidence", id)
		if raw == nil {
			continue
		}
		ev, err := decode[model.Evidence](raw)
		if err != nil {
			continue
		}
		auth := llm.AuthorityNone
		src := ev.Provenance
		if src == "" {
			src = ev.Source
		}
		if ev.Source == "inline" {
			auth = llm.AuthorityUser
		}
		out = append(out, map[string]any{
			"id": ev.ID, "name": ev.Name, "status": ev.Status, "source": src, "authority": auth,
		})
	}
	return out
}

func sourceAuthority(lookupSource string) (string, string) {
	src := strings.TrimSpace(lookupSource)
	if src == "" {
		src = "evidence_source:unknown"
	}
	if src == "inline" {
		return src, llm.AuthorityUser
	}
	return src, llm.AuthorityNone
}
