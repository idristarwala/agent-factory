package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

// outsideTools are the MCP tools of a domain that one discovery run may use. Only
// read-only tools are offered. Anything that changes a live system goes through an
// approved action, never through a discovery agent.
type outsideTools struct {
	f     *Factory
	ctx   context.Context
	d     model.Domain
	runID string
	// granted names the tools these agents were given. all offers every read-only
	// tool, for a pack that names no agents.
	granted []string
	all     bool

	once    sync.Once
	offered []registeredTool
	writes  []string
	err     error
}

func hasMCP(f *Factory, d model.Domain) bool {
	return len(d.MCP) > 0 || len(f.loadedDomain(d.ID).MCP) > 0
}

// agentOutsideTools returns nil when the domain has no MCP servers.
func (f *Factory) agentOutsideTools(ctx context.Context, d model.Domain, runID string, granted []string, all bool) *outsideTools {
	if !hasMCP(f, d) {
		return nil
	}
	return &outsideTools{f: f, ctx: ctx, d: d, runID: runID, granted: granted, all: all}
}

// loopOutsideTools are the MCP tools for the hypothesis loop, which works for the
// whole team. Canaries mean a sealed run. Nothing audits what this loop reads from
// a server, so a sealed run gets none.
func (f *Factory) loopOutsideTools(ctx context.Context, runID string, req InvestigationRequest) *outsideTools {
	d, err := f.getDomain(req.DomainID)
	if err != nil || len(req.Canaries) > 0 {
		return nil
	}
	var granted []string
	for _, agent := range d.Specialists {
		granted = append(granted, agent.Tools...)
	}
	return f.agentOutsideTools(ctx, d, runID, granted, len(d.Specialists) == 0)
}

// discoveryMCPTools lists the MCP tools of a domain under the names discovery
// agents see. A tool that shares its name with a built-in one gets its server's
// name in front, so it cannot pose as the built-in.
func (f *Factory) discoveryMCPTools(d model.Domain) ([]registeredTool, error) {
	tools, err := f.domainTools(d)
	if err != nil {
		return nil, err
	}
	builtin := map[string]bool{}
	for _, tool := range f.discoveryRegistryTools(d) {
		builtin[tool.Name] = true
	}
	var out []registeredTool
	for _, tool := range tools {
		if tool.Client == nil {
			continue
		}
		if builtin[tool.Name] || investigate.IsTool(tool.Name) {
			tool.OriginalName = first(tool.OriginalName, tool.Name)
			tool.Name = tool.Server + "__" + tool.OriginalName
		}
		out = append(out, tool)
	}
	return out, nil
}

// mayExplore reports whether a discovery agent may be given the tool.
func (f *Factory) mayExplore(d model.Domain, tool registeredTool) bool {
	return tool.ReadOnly && f.gov().CurrentToolTier(d, "", tool.Name) != model.ToolTierNever
}

func (o *outsideTools) load() {
	o.once.Do(func() {
		tools, err := o.f.discoveryMCPTools(o.d)
		if err != nil {
			o.err = fmt.Errorf("%s", untrusted.ScrubText(err.Error()))
			o.f.event("discovery_mcp_failed", map[string]any{"domain_id": o.d.ID, "investigation_id": o.runID, "reason": o.err.Error()})
			return
		}
		for _, tool := range tools {
			switch {
			case !tool.ReadOnly:
				o.writes = append(o.writes, tool.Name)
			case (o.all || slices.Contains(o.granted, tool.Name)) && o.f.mayExplore(o.d, tool):
				o.offered = append(o.offered, tool)
			}
		}
	})
}

// problem says why the servers could not be used, if they could not.
func (o *outsideTools) problem() error {
	o.load()
	return o.err
}

func (o *outsideTools) offers(name string) bool {
	o.load()
	_, ok := findTool(o.offered, name)
	return ok
}

func (o *outsideTools) Tools() []investigate.Tool {
	o.load()
	out := make([]investigate.Tool, 0, len(o.offered))
	for _, tool := range o.offered {
		out = append(out, investigate.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema})
	}
	return out
}

func (o *outsideTools) Call(ctx context.Context, name string, args map[string]any) (investigate.OutsideResult, error) {
	o.load()
	tool, ok := findTool(o.offered, name)
	if !ok {
		reason := fmt.Sprintf("tool %q was not granted to this investigation", name)
		if slices.Contains(o.writes, name) {
			reason = fmt.Sprintf("tool %q is not marked read_only and cannot run in discovery; report the finding, and propose the change as an action", name)
		}
		o.f.event("tool_refused", map[string]any{"domain_id": o.d.ID, "investigation_id": o.runID, "tool_name": name, "reason": reason})
		return investigate.OutsideResult{}, fmt.Errorf("%s", reason)
	}
	trace := o.f.runtimeRunner().RunOutsideTool(ctx, o.runID, o.d, tool, args, o.f.domainLessons(o.d.ID))
	o.f.event("discovery_mcp_call", map[string]any{"domain_id": o.d.ID, "investigation_id": o.runID, "server": tool.Server, "tool_name": name, "failed": trace.IsError})
	text := strings.TrimSpace(fmt.Sprint(trace.Result))
	if trace.IsError && !trace.Untrusted {
		return investigate.OutsideResult{}, fmt.Errorf("%s", text)
	}
	return investigate.OutsideResult{Text: text, Failed: trace.IsError}, nil
}

// forLoop answers a call of the hypothesis loop, which fences every tool result.
func (o *outsideTools) forLoop(name string, args map[string]any) (any, error) {
	got, err := o.Call(o.ctx, name, args)
	if err != nil {
		return nil, err
	}
	text := discovery.ClipText(got.Text, 3000, "the rest of the answer was left out")
	if got.Failed {
		return map[string]any{"tool_failed": true, "message": text}, nil
	}
	return text, nil
}

func (f *Factory) domainLessons(domainID string) []model.Lesson {
	var out []model.Lesson
	for _, lesson := range f.activeLessons() {
		if lesson.DomainID == domainID {
			out = append(out, lesson)
		}
	}
	return out
}

// packTools describes the MCP tools a steward may give the agents of a pack.
func (f *Factory) packTools(ctx context.Context, d model.Domain) ([]map[string]any, error) {
	if err := ctx.Err(); err != nil || !hasMCP(f, d) {
		return nil, err
	}
	tools, err := f.discoveryMCPTools(d)
	if err != nil {
		return nil, fmt.Errorf("%s", untrusted.ScrubText(err.Error()))
	}
	var out []map[string]any
	for _, tool := range tools {
		if f.mayExplore(d, tool) {
			out = append(out, map[string]any{"name": tool.Name, "purpose": tool.Description})
		}
	}
	return out, nil
}

// staffPack gives an investigation pack the agents and kept detectors the steward designed. What the
// pack itself says, such as its goal, SKILL.md, servers, and limits, stays.
func (f *Factory) staffPack(d model.Domain, def *domains.Domain) (model.Domain, error) {
	d.Specialists = def.Specialists
	if len(d.PatternVocab.Tools) > 0 {
		for _, name := range def.PatternVocab.Tools {
			d.PatternVocab.Tools = appendUnique(d.PatternVocab.Tools, name)
		}
	}
	if len(def.PatternVocab.Detectors) > 0 {
		d.PatternVocab.Detectors = append([]model.PatternDetector{}, def.PatternVocab.Detectors...)
		d.CodeMode.Enabled = true
	}
	if len(def.PatternVocab.DetectorVersions) > 0 {
		d.PatternVocab.DetectorVersions = append([]model.PatternDetector{}, def.PatternVocab.DetectorVersions...)
	}
	if d.SpecialistPolicy.MaxTotalTokens == 0 {
		d.SpecialistPolicy.MaxTotalTokens = def.SpecialistPolicy.MaxTotalTokens
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return d, err
	}
	names := []string{}
	for _, agent := range d.Specialists {
		names = append(names, agent.ID)
	}
	f.event("pack_staffed", map[string]any{"domain_id": d.ID, "agents": names})
	return d, nil
}

func stewardStaffed(d model.Domain) bool {
	for _, agent := range d.Specialists {
		if agent.CreatedBy != "steward" {
			return false
		}
	}
	return len(d.Specialists) > 0
}
