package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) rehydratePeople() error {
	rows, err := f.listKind("person")
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.People == nil {
		f.People = map[string]model.Person{}
	}
	for _, raw := range rows {
		person, err := decode[model.Person](raw)
		if err != nil {
			return err
		}
		if person.ID == "" {
			continue
		}
		f.People[f.mapKey(person.ID)] = person
	}
	return nil
}

func (f *Factory) rememberLoadedDomain(d model.Domain, servers []domains.MCPServer, prompts map[string]string, fromHTTP bool) {
	loaded := LoadedDomain{
		ID: d.ID, Version: d.PackVersion, Hash: d.DomainVersion, Skill: d.Skill, Rules: d.OfflineRules,
		MCP: append([]domains.MCPServer{}, servers...), Dir: d.DomainDir, MaxToolSteps: d.MaxToolSteps, MaxTurns: d.MaxTurns,
		MCPReadOnly: d.MCPReadOnly, MutatingTools: append([]string{}, d.MutatingTools...),
		ReadOnlyTools: append([]string{}, d.ReadOnlyTools...), ToolTimeoutSeconds: d.ToolTimeoutSeconds,
		OperatorLoaded: d.DomainDir != "" && !fromHTTP, RolePrompts: copyStringMap(prompts),
	}
	if len(loaded.MCP) == 0 {
		for _, item := range d.MCP {
			loaded.MCP = append(loaded.MCP, mcpServerFromModel(item))
		}
	}
	if len(loaded.RolePrompts) == 0 {
		loaded.RolePrompts = copyStringMap(d.RolePrompts)
	}
	_ = f.persistLoadedMCPSecrets(d.ID, loaded.MCP)
	f.mu.Lock()
	if f.Domains == nil {
		f.Domains = map[string]LoadedDomain{}
	}
	f.Domains[f.mapKey(d.ID)] = loaded
	f.mu.Unlock()
}

func (f *Factory) markRuntimeReady(id string) {
	f.mu.Lock()
	if f.runtimeReady == nil {
		f.runtimeReady = map[string]bool{}
	}
	f.runtimeReady[f.mapKey(id)] = true
	f.mu.Unlock()
}

func (f *Factory) runtimeIsReady(id string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.runtimeReady[f.mapKey(id)]
}

func (f *Factory) ensureDomainRuntime(d model.Domain) error {
	if d.ID == "" || f.runtimeIsReady(d.ID) {
		return nil
	}
	loaded := f.loadedDomain(d.ID)
	f.mu.RLock()
	needBind := f.Declaratives[f.mapKey(d.ID)] == nil
	f.mu.RUnlock()
	needMCP := false
	if len(d.MCP) > 0 || len(loaded.MCP) > 0 {
		f.mcpMu.Lock()
		needMCP = f.mcpSess[f.mapKey(d.ID)] == nil
		f.mcpMu.Unlock()
	}
	needTargets := false
	for _, item := range d.ActionTargets {
		if f.targetFor(item.Name) == nil {
			needTargets = true
			break
		}
	}
	if loaded.ID != "" && !needBind && !needMCP && !needTargets {
		return nil
	}
	return f.restoreDomainRuntime(d, false)
}

func (f *Factory) restoreDomainRuntime(d model.Domain, failBind bool) error {
	loaded := LoadedDomain{
		ID: d.ID, Version: d.PackVersion, Hash: d.DomainVersion, Skill: d.Skill, Rules: d.OfflineRules,
		Dir: d.DomainDir, MaxToolSteps: d.MaxToolSteps, MaxTurns: d.MaxTurns,
		MCPReadOnly: d.MCPReadOnly, MutatingTools: append([]string{}, d.MutatingTools...),
		ReadOnlyTools: append([]string{}, d.ReadOnlyTools...), ToolTimeoutSeconds: d.ToolTimeoutSeconds,
		OperatorLoaded: d.DomainDir != "", RolePrompts: copyStringMap(d.RolePrompts),
	}
	runtime := d
	if merged, err := f.runtimeDomain(d); err == nil {
		runtime = merged
		loaded.ReadOnlyTools = append([]string{}, runtime.ReadOnlyTools...)
	}
	for _, item := range runtime.MCP {
		loaded.MCP = append(loaded.MCP, mcpServerFromModel(item))
	}
	if len(loaded.RolePrompts) == 0 && strings.TrimSpace(d.DomainDir) != "" {
		if pack, loadErr := domains.Load(d.DomainDir); loadErr == nil && pack != nil {
			loaded.RolePrompts = copyStringMap(pack.RolePrompts)
			if loaded.Skill == "" {
				loaded.Skill = pack.Skill
			}
			if len(loaded.MCP) == 0 {
				loaded.MCP = append([]domains.MCPServer{}, pack.MCP...)
			}
		}
	}
	if err := f.persistLoadedMCPSecrets(d.ID, loaded.MCP); err != nil && failBind {
		return err
	}
	f.mu.Lock()
	if f.Domains == nil {
		f.Domains = map[string]LoadedDomain{}
	}
	f.Domains[f.mapKey(d.ID)] = loaded
	f.mu.Unlock()

	if len(d.PinnedAddons) > 0 {
		if err := f.pinDeclaredAddons(d.ID, d.PinnedAddons, "operator"); err != nil && failBind {
			return err
		}
	}
	if err := f.bindDeclarativeSources(&domains.Domain{ID: d.ID, Sources: d.Sources, MCP: loaded.MCP}, !loaded.OperatorLoaded); err != nil {
		if failBind {
			return err
		}
		f.event("rehydrate_source_failed", map[string]any{"domain_id": d.ID, "reason": err.Error()})
	}
	mcpErr := f.connectDomainMCP(runtime)
	if mcpErr != nil {
		f.event("rehydrate_mcp_failed", map[string]any{"domain_id": d.ID, "reason": mcpErr.Error()})
	}
	if loaded.OperatorLoaded && len(d.ActionTargets) > 0 {
		if err := f.registerPersistedActionTargets(d.ActionTargets); err != nil {
			f.event("rehydrate_target_failed", map[string]any{"domain_id": d.ID, "reason": err.Error()})
		}
	}
	if mcpErr == nil {
		f.markRuntimeReady(d.ID)
	}
	return nil
}

func actionTargetsFromDomain(targets []domains.ActionTarget) []model.ActionTarget {
	out := make([]model.ActionTarget, 0, len(targets))
	for _, item := range targets {
		out = append(out, model.ActionTarget{
			Name: item.Name, Kind: item.Kind, URL: item.URL, StateURL: item.StateURL, LookupURL: item.LookupURL,
			Token: item.Token, Headers: item.Headers, TimeoutSeconds: item.TimeoutSeconds, Transport: item.Transport,
			Command: item.Command, Args: append([]string{}, item.Args...), Tool: item.Tool, StateTool: item.StateTool,
			LookupTool: item.LookupTool, UndoURL: item.UndoURL, ReadbackURL: item.ReadbackURL, UndoTool: item.UndoTool, Path: item.Path,
		})
	}
	return out
}

func (f *Factory) registerPersistedActionTargets(targets []model.ActionTarget) error {
	converted := make([]domains.ActionTarget, 0, len(targets))
	for _, item := range targets {
		if f.targetFor(item.Name) != nil {
			continue
		}
		converted = append(converted, domains.ActionTarget{
			Name: item.Name, Kind: item.Kind, URL: item.URL, StateURL: item.StateURL, LookupURL: item.LookupURL,
			Token: item.Token, Headers: item.Headers, TimeoutSeconds: item.TimeoutSeconds, Transport: item.Transport,
			Command: item.Command, Args: append([]string{}, item.Args...), Tool: item.Tool, StateTool: item.StateTool,
			LookupTool: item.LookupTool, UndoURL: item.UndoURL, ReadbackURL: item.ReadbackURL, UndoTool: item.UndoTool, Path: item.Path,
		})
	}
	if len(converted) == 0 {
		return nil
	}
	return f.registerDomainActionTargets(converted)
}
