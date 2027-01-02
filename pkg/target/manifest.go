package target

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/mcp"
)

// Options connects opened targets to the factory that runs them. The zero
// value uses the egress policy from the environment and pins tools in memory.
type Options struct {
	Egress       *egress.Policy
	LoadManifest func(name string) (ToolManifest, error)
	// SaveManifest stores approved tools. An empty actorID means the first
	// connection approved them.
	SaveManifest func(name, actorID string, manifest ToolManifest) error
	Audit        func(kind string, body map[string]any)
}

// ToolManifest holds the approved digest of each tool a target uses. A tool the
// server does not list has an empty digest.
type ToolManifest struct {
	Source  string
	Digests map[string]string
}

// ManifestStatus compares the tools a target uses with the approved ones.
type ManifestStatus struct {
	Target   string            `json:"target"`
	Digest   string            `json:"digest"`
	Current  map[string]string `json:"current"`
	Approved map[string]string `json:"approved"`
	Changed  []string          `json:"changed"`
}

func (m *MCP) usedTools() []string {
	var out []string
	for _, name := range []string{m.Tool, m.StateTool, m.LookupTool, m.UndoTool} {
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

func (m *MCP) currentDigests(ctx context.Context) (map[string]string, error) {
	tools, err := m.client.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	all := mcp.ToolDigests(tools)
	used := map[string]string{}
	for _, name := range m.usedTools() {
		used[name] = all[name]
	}
	return used, nil
}

// pin loads the approved tools, or approves the current ones on first use.
func (m *MCP) pin(ctx context.Context, source string) error {
	m.source = source
	current, err := m.currentDigests(ctx)
	if err != nil {
		return err
	}
	if m.opts.LoadManifest != nil {
		stored, err := m.opts.LoadManifest(m.N)
		if err != nil {
			return err
		}
		if stored.Source == source {
			// Only a tool that is new in the configuration takes its current
			// digest. The others keep the approved one.
			pins, added := map[string]string{}, false
			for name, digest := range current {
				approved, ok := stored.Digests[name]
				if !ok {
					approved, added = digest, true
				}
				pins[name] = approved
			}
			if !added {
				m.setPins(pins)
				return nil
			}
			return m.savePins("", pins)
		}
	}
	return m.savePins("", current)
}

func (m *MCP) savePins(actorID string, digests map[string]string) error {
	if m.opts.SaveManifest != nil {
		if err := m.opts.SaveManifest(m.N, actorID, ToolManifest{Source: m.source, Digests: digests}); err != nil {
			return err
		}
	}
	m.setPins(digests)
	return nil
}

func (m *MCP) setPins(digests map[string]string) {
	m.mu.Lock()
	m.pins = digests
	m.mu.Unlock()
}

func (m *MCP) changedTools(current map[string]string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, name := range m.usedTools() {
		if m.pins[name] != current[name] {
			out = append(out, name)
		}
	}
	return out
}

// checkTools refuses a change when a tool differs from what was approved.
func (m *MCP) checkTools(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, clientTimeout(m.client))
	defer cancel()
	status, err := m.ToolManifest(ctx)
	if err != nil {
		return fmt.Errorf("the target's tools could not be checked: %w", err)
	}
	if len(status.Changed) == 0 {
		return nil
	}
	if m.opts.Audit != nil {
		m.opts.Audit("action_target_manifest_refused", map[string]any{
			"target": m.N, "tools": status.Changed, "approved": status.Approved, "observed": status.Current,
		})
	}
	return fmt.Errorf("target tool %s changed after it was approved", strings.Join(status.Changed, ", "))
}

// ToolManifest reads the tools the server offers now and compares them.
func (m *MCP) ToolManifest(ctx context.Context) (ManifestStatus, error) {
	current, err := m.currentDigests(ctx)
	if err != nil {
		return ManifestStatus{}, err
	}
	changed := m.changedTools(current)
	if len(changed) > 0 && m.opts.LoadManifest != nil {
		// Another process may have approved the change.
		stored, err := m.opts.LoadManifest(m.N)
		if err != nil {
			return ManifestStatus{}, err
		}
		if stored.Source == m.source {
			m.setPins(stored.Digests)
			changed = m.changedTools(current)
		}
	}
	m.mu.Lock()
	approved := m.pins
	m.mu.Unlock()
	return ManifestStatus{Target: m.N, Digest: mcp.ManifestDigest(current), Current: current, Approved: approved, Changed: changed}, nil
}

// ApproveTools approves the current tools if digest is the one that was reviewed.
func (m *MCP) ApproveTools(ctx context.Context, actorID, digest string) error {
	if strings.TrimSpace(actorID) == "" {
		return fmt.Errorf("approving tools needs an actor")
	}
	current, err := m.currentDigests(ctx)
	if err != nil {
		return err
	}
	if mcp.ManifestDigest(current) != strings.TrimSpace(digest) {
		return fmt.Errorf("the tools changed after they were reviewed; list them again")
	}
	return m.savePins(actorID, current)
}
