package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/untrusted"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

const mcpManifestKind = "mcp_manifest"

// mcpManifest records the tools approved for one MCP server or action target.
// The first connection approves what it finds. After that, only a person with
// owner or policy authority can change it.
type mcpManifest struct {
	DomainID string `json:"domain_id,omitempty"`
	Server   string `json:"server"`
	// Source identifies the configured command or URL. Pointing the
	// configuration at another server starts a new manifest.
	Source     string            `json:"source"`
	Tools      map[string]string `json:"tools"`
	Digest     string            `json:"digest"`
	ApprovedBy string            `json:"approved_by"`
	ApprovedAt string            `json:"approved_at"`
}

// MCPToolStatus compares one tool with the approved manifest.
type MCPToolStatus struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Status is approved, changed, or new.
	Status string `json:"status"`
	Digest string `json:"digest"`
}

// MCPServerTools is what one MCP server offers now.
type MCPServerTools struct {
	Server string          `json:"server"`
	Digest string          `json:"digest"`
	Tools  []MCPToolStatus `json:"tools"`
}

func mcpManifestID(domainID, server string) string { return "domain/" + domainID + "/" + server }

func targetManifestID(name string) string { return "target/" + name }

func mcpServerSource(server domains.MCPServer) string {
	return mcp.SourceDigest(server.URL, server.Argv())
}

func (f *Factory) saveMCPManifest(id string, rec mcpManifest, event string) error {
	rec.Digest = mcp.ManifestDigest(rec.Tools)
	rec.ApprovedAt = f.Clock.NowISO()
	if err := f.save(mcpManifestKind, id, rec); err != nil {
		return err
	}
	body := map[string]any{"server": rec.Server, "tools": len(rec.Tools), "digest": rec.Digest, "actor_id": rec.ApprovedBy}
	if rec.DomainID != "" {
		body["domain_id"] = rec.DomainID
	}
	f.event(event, body)
	return nil
}

// approvedMCPTools returns the approved digests, and approves the current tools
// when this server has no manifest yet.
func (f *Factory) approvedMCPTools(d model.Domain, name string, server domains.MCPServer, tools []mcp.Tool) (map[string]string, error) {
	id := mcpManifestID(d.ID, name)
	rec, err := store.GetTyped[mcpManifest](f.Store, mcpManifestKind, id)
	if err != nil {
		return nil, err
	}
	if source := mcpServerSource(server); rec.Source != source {
		rec = mcpManifest{DomainID: d.ID, Server: name, Source: source, Tools: mcp.ToolDigests(tools), ApprovedBy: "first_connection"}
		if err := f.saveMCPManifest(id, rec, "mcp_manifest_pinned"); err != nil {
			return nil, err
		}
	}
	return rec.Tools, nil
}

// activateMCPTools builds the usable tools from what each server lists. A tool
// that is new or differs from its approved digest is left out and audited once.
func (f *Factory) activateMCPTools(d model.Domain, sess *mcpSession, listed [][]mcp.Tool) ([]registeredTool, map[string]string, error) {
	loaded := f.mcpDomain(d)
	var active []registeredTool
	held := map[string]string{}
	for i, tools := range listed {
		server := sess.servers[i]
		approved, err := f.approvedMCPTools(d, mcpServerName(d, loaded, i), server, tools)
		if err != nil {
			return nil, nil, fmt.Errorf("mcp tool manifest %s: %w", server.Name, err)
		}
		for _, tool := range tools {
			digest := mcp.ToolDigest(tool)
			if approved[tool.Name] != digest {
				held[server.Name+"/"+tool.Name] = digest
				f.mcpMu.Lock()
				known := sess.held[server.Name+"/"+tool.Name] == digest
				f.mcpMu.Unlock()
				if !known {
					f.event("mcp_tool_quarantined", map[string]any{
						"domain_id": d.ID, "server": server.Name, "tool": tool.Name, "reason": mcpToolStatus(approved, tool.Name, digest),
						"approved_digest": approved[tool.Name], "observed_digest": digest,
					})
				}
				continue
			}
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			active = append(active, registeredTool{
				Server: server.Name, Name: tool.Name, Description: untrusted.FenceDescription(server.Name, tool.Description),
				InputSchema: schema, ReadOnly: operatorMarkedReadOnly(server, tool.Name, d, loaded), Client: sess.clients[i], Digest: digest,
			})
		}
	}
	return active, held, nil
}

func mcpToolStatus(approved map[string]string, name, digest string) string {
	switch approved[name] {
	case digest:
		return "approved"
	case "":
		return "new"
	default:
		return "changed"
	}
}

// mcpTools returns a copy of the usable tools.
func (f *Factory) mcpTools(sess *mcpSession) []registeredTool {
	f.mcpMu.Lock()
	defer f.mcpMu.Unlock()
	return append([]registeredTool{}, sess.tools...)
}

func (f *Factory) mcpToolHeld(sess *mcpSession, server, tool string) bool {
	f.mcpMu.Lock()
	defer f.mcpMu.Unlock()
	return sess.held[server+"/"+tool] != ""
}

func (f *Factory) connectedMCP(domainID string) (model.Domain, *mcpSession, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return d, nil, err
	}
	if d, err = f.runtimeDomain(d); err != nil {
		return d, nil, err
	}
	sess, err := f.ensureMCP(d)
	if err != nil {
		return d, nil, err
	}
	if sess == nil {
		return d, nil, f.refuse("mcp", "the domain has no MCP servers")
	}
	return d, sess, f.refreshMCPTools(d, sess)
}

// MCPTools lists what the MCP servers of a domain offer and how each tool
// compares with the approved manifest.
func (f *Factory) MCPTools(domainID string) ([]MCPServerTools, error) {
	d, sess, err := f.connectedMCP(domainID)
	if err != nil {
		return nil, err
	}
	f.mcpMu.Lock()
	listed := append([][]mcp.Tool{}, sess.listed...)
	f.mcpMu.Unlock()
	var out []MCPServerTools
	for i, tools := range listed {
		name := mcpServerName(d, f.mcpDomain(d), i)
		approved, err := f.approvedMCPTools(d, name, sess.servers[i], tools)
		if err != nil {
			return nil, err
		}
		view := MCPServerTools{Server: name, Digest: mcp.ManifestDigest(mcp.ToolDigests(tools))}
		for _, tool := range tools {
			digest := mcp.ToolDigest(tool)
			view.Tools = append(view.Tools, MCPToolStatus{
				Name: tool.Name, Description: tool.Description, Digest: digest, Status: mcpToolStatus(approved, tool.Name, digest),
			})
		}
		out = append(out, view)
	}
	return out, nil
}

// ApproveMCPTools approves what a server offers now. The digest must be the one
// MCPTools showed, so a change after the review is not approved unseen.
func (f *Factory) ApproveMCPTools(actorID, domainID, server, digest string) error {
	if _, err := f.requirePolicyActor(actorID, "mcp"); err != nil {
		return err
	}
	d, sess, err := f.connectedMCP(domainID)
	if err != nil {
		return err
	}
	f.mcpMu.Lock()
	listed := append([][]mcp.Tool{}, sess.listed...)
	f.mcpMu.Unlock()
	for i, tools := range listed {
		name := mcpServerName(d, f.mcpDomain(d), i)
		if name != server {
			continue
		}
		digests := mcp.ToolDigests(tools)
		if mcp.ManifestDigest(digests) != strings.TrimSpace(digest) {
			return f.refuse("mcp", "the tools changed after they were reviewed; list them again")
		}
		rec := mcpManifest{DomainID: d.ID, Server: name, Source: mcpServerSource(sess.servers[i]), Tools: digests, ApprovedBy: actorID}
		if err := f.saveMCPManifest(mcpManifestID(d.ID, name), rec, "mcp_manifest_approved"); err != nil {
			return err
		}
		return f.refreshMCPTools(d, sess)
	}
	return f.refuse("mcp", "unknown MCP server "+server)
}

// TargetOptions gives action targets this factory's egress policy, its stored
// tool manifests, and its audit log.
func (f *Factory) TargetOptions() publictarget.Options {
	policy := f.EgressPolicy()
	return publictarget.Options{
		Egress: &policy,
		LoadManifest: func(name string) (publictarget.ToolManifest, error) {
			rec, err := store.GetTyped[mcpManifest](f.Store, mcpManifestKind, targetManifestID(name))
			return publictarget.ToolManifest{Source: rec.Source, Digests: rec.Tools}, err
		},
		SaveManifest: func(name, actorID string, manifest publictarget.ToolManifest) error {
			event := "mcp_manifest_approved"
			if actorID == "" {
				actorID, event = "first_connection", "mcp_manifest_pinned"
			}
			return f.saveMCPManifest(targetManifestID(name), mcpManifest{
				Server: name, Source: manifest.Source, Tools: manifest.Digests, ApprovedBy: actorID,
			}, event)
		},
		Audit: f.event,
	}
}

// pinnedTarget is an action target whose tools come from an MCP server.
type pinnedTarget interface {
	ToolManifest(ctx context.Context) (publictarget.ManifestStatus, error)
	ApproveTools(ctx context.Context, actorID, digest string) error
}

func (f *Factory) pinnedTarget(name string) (pinnedTarget, error) {
	f.mu.RLock()
	item, ok := f.Targets[name].(pinnedTarget)
	f.mu.RUnlock()
	if !ok {
		return nil, f.refuse("mcp", "unknown MCP action target "+name)
	}
	return item, nil
}

// TargetTools compares the tools of an MCP action target with the approved ones.
func (f *Factory) TargetTools(name string) (publictarget.ManifestStatus, error) {
	item, err := f.pinnedTarget(name)
	if err != nil {
		return publictarget.ManifestStatus{}, err
	}
	return item.ToolManifest(context.Background())
}

// ApproveTargetTools approves the current tools of an MCP action target.
func (f *Factory) ApproveTargetTools(actorID, name, digest string) error {
	if _, err := f.requirePolicyActor(actorID, "mcp"); err != nil {
		return err
	}
	item, err := f.pinnedTarget(name)
	if err != nil {
		return err
	}
	return item.ApproveTools(context.Background(), actorID, digest)
}
