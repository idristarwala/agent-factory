package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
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
		if spec.Kind == source.KindMCP && stdio[spec.Server] {
			return fmt.Errorf("HTTP API cannot choose a stdio MCP command")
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
	if prev := f.Declaratives[loaded.ID]; prev != nil {
		_ = prev.Close()
	}
	if f.Declaratives == nil {
		f.Declaratives = map[string]*source.Declarative{}
	}
	f.Declaratives[loaded.ID] = decl
	custom := f.CustomSources[loaded.ID]
	f.Sources[loaded.ID] = source.Bind(custom, decl)
	f.mu.Unlock()
	_ = fromHTTP
	return nil
}

func (f *Factory) closeDeclaratives() {
	f.mu.Lock()
	items := make([]*source.Declarative, 0, len(f.Declaratives))
	for _, item := range f.Declaratives {
		items = append(items, item)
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

func (c domainMCPCaller) CallReadOnly(server, tool string, args map[string]any) (any, error) {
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
	loaded := c.factory.loadedDomain(d.ID)
	for _, item := range sess.tools {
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
		ctx, cancel := context.WithTimeout(context.Background(), toolTimeout(d, loaded))
		defer cancel()
		return item.Client.CallTool(ctx, name, args)
	}
	return nil, fmt.Errorf("unknown mcp tool %s/%s", server, tool)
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
