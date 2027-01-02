package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const (
	// toolReviewer decides about changed MCP tools in domains where agents decide.
	toolReviewer = "agent:tool-review"
	// maxToolReviewRounds is how many reviews one server gets in a day, so it
	// cannot send new wordings until one is let through.
	maxToolReviewRounds = 5
	// maxReviewedToolBytes bounds the definitions in one review. A tool that is
	// larger on its own waits for a person.
	maxReviewedToolBytes = 48 << 10
	// maxToolReviews bounds the decisions kept per server. What a person decided
	// is always kept.
	maxToolReviews = 50
	toolReviewTime = 2 * time.Minute
	// toolReviewRetry is the wait after a review that gave no usable answer.
	toolReviewRetry = 10 * time.Minute
)

var (
	errNoToolManifest  = errors.New("no approved tools are recorded for this server")
	errNoAgentApproval = errors.New("no agent approved the current version of this tool")
)

// mcpToolReview is one decision about one definition of a tool.
type mcpToolReview struct {
	Tool     string `json:"tool"`
	Digest   string `json:"digest"`
	Approved bool   `json:"approved"`
	Reason   string `json:"reason"`
	By       string `json:"by"`
	At       string `json:"at"`
	// Previous is the definition that an approval replaced. It is empty when the
	// tool was new. An undo brings it back.
	PreviousDigest string    `json:"previous_digest,omitempty"`
	Previous       *mcp.Tool `json:"previous,omitempty"`
}

func (m mcpManifest) lastReview(tool, digest string) *mcpToolReview {
	for i := len(m.Reviews) - 1; i >= 0; i-- {
		if m.Reviews[i].Tool == tool && m.Reviews[i].Digest == digest {
			return &m.Reviews[i]
		}
	}
	return nil
}

func (m *mcpManifest) addReview(review mcpToolReview) {
	m.Reviews = append(m.Reviews, review)
	for i := 0; i < len(m.Reviews) && len(m.Reviews) > maxToolReviews; {
		if m.Reviews[i].By == toolReviewer {
			m.Reviews = append(m.Reviews[:i], m.Reviews[i+1:]...)
			continue
		}
		i++
	}
}

// approveTool makes one definition the approved one. A nil definition with an
// empty digest removes the tool.
func (m *mcpManifest) approveTool(name, digest string, definition *mcp.Tool) {
	if digest == "" {
		delete(m.Tools, name)
		delete(m.Definitions, name)
	} else {
		m.Tools[name] = digest
		delete(m.Definitions, name)
		if definition != nil {
			if m.Definitions == nil {
				m.Definitions = map[string]mcp.Tool{}
			}
			m.Definitions[name] = *definition
		}
	}
	m.Digest = mcp.ManifestDigest(m.Tools)
}

func (m mcpManifest) definition(name string) *mcp.Tool {
	if tool, ok := m.Definitions[name]; ok {
		return &tool
	}
	return nil
}

func toolDefinitions(tools []mcp.Tool) map[string]mcp.Tool {
	out := make(map[string]mcp.Tool, len(tools))
	for _, tool := range tools {
		if _, seen := out[tool.Name]; !seen {
			out[tool.Name] = tool
		}
	}
	return out
}

// changeMCPManifest reads and writes a manifest in one transaction, so a review
// cannot overwrite what a person decided in another process.
func (f *Factory) changeMCPManifest(id string, change func(*mcpManifest) error) error {
	return f.Store.Tx(func(tx *sql.Tx) error {
		raw, err := f.Store.GetTxForUpdate(tx, mcpManifestKind, id)
		if err != nil {
			return err
		}
		if raw == nil {
			return errNoToolManifest
		}
		rec, err := decode[mcpManifest](raw)
		if err != nil {
			return err
		}
		if err := change(&rec); err != nil {
			return err
		}
		return f.Store.PutTx(tx, mcpManifestKind, id, rec)
	})
}

// usableMCPTools refreshes the tools and settles the ones that changed. Where
// agents decide, a reviewing agent takes the place of a person.
func (f *Factory) usableMCPTools(ctx context.Context, d model.Domain, sess *mcpSession) error {
	if err := f.refreshMCPTools(d, sess); err != nil {
		return err
	}
	f.mcpMu.Lock()
	waiting := len(sess.held) > 0
	f.mcpMu.Unlock()
	if !waiting {
		return nil
	}
	// One review at a time. A request that waited here finds the decision.
	sess.reviewMu.Lock()
	defer sess.reviewMu.Unlock()
	f.mcpMu.Lock()
	listed := append([][]mcp.Tool{}, sess.listed...)
	f.mcpMu.Unlock()
	loaded := f.mcpDomain(d)
	for i, tools := range listed {
		if err := f.settleMCPTools(ctx, d, sess, mcpServerName(d, loaded, i), i, tools); err != nil {
			return err
		}
	}
	return f.refreshMCPTools(d, sess)
}

type toolChange struct {
	id     string
	tool   mcp.Tool
	digest string
	brief  map[string]any
	size   int
}

// settleMCPTools decides about the undecided changes of one server, or tells the
// owner that they wait.
func (f *Factory) settleMCPTools(ctx context.Context, d model.Domain, sess *mcpSession, server string, index int, tools []mcp.Tool) error {
	approved, err := f.mcpManifest(d, server, sess.servers[index], tools)
	if err != nil {
		return err
	}
	loaded := f.mcpDomain(d)
	var changes []toolChange
	for _, tool := range tools {
		digest := mcp.ToolDigest(tool)
		if approved.Tools[tool.Name] == digest {
			continue
		}
		if last := approved.lastReview(tool.Name, digest); last != nil && !last.Approved {
			continue
		}
		change := toolChange{id: strconv.Itoa(len(changes) + 1), tool: tool, digest: digest}
		text, before := toolText(&tool), "this tool is new"
		if approved.Tools[tool.Name] != "" {
			before = "not recorded"
			if old := approved.definition(tool.Name); old != nil {
				before = toolText(old)
			}
		}
		change.size = len(text) + len(before)
		change.brief = map[string]any{
			"id": change.id, "approved_definition": untrusted.Fence(before), "new_definition": untrusted.Fence(text),
			"may_only_read": operatorMarkedReadOnly(sess.servers[index], tool.Name, d, loaded),
		}
		changes = append(changes, change)
	}
	for len(changes) > 0 && f.gov().AgentsReview(d) {
		if clock.Before(f.Clock.NowISO(), sess.reviewAfter) {
			return nil
		}
		batch, size := 0, 0
		for batch < len(changes) && size+changes[batch].size <= maxReviewedToolBytes {
			size += changes[batch].size
			batch++
		}
		if batch == 0 {
			f.tellToolWaits(d, server, changes[:1], "its definition is too long for an agent to review")
			changes = changes[1:]
			continue
		}
		allowed, err := f.startToolReview(d.ID, server, approved.Source)
		if err != nil {
			return err
		}
		if !allowed {
			f.tellToolWaits(d, server, changes, "its server changed too often today for an agent to review it")
			return nil
		}
		if err := f.tracedToolReview(ctx, d, server, approved, changes[:batch]); err != nil {
			f.event("mcp_tool_review_failed", map[string]any{"domain_id": d.ID, "server": server, "tools": batch, "error": untrusted.ScrubText(err.Error())})
			sess.reviewAfter = clock.Format(f.Clock.Now().Add(toolReviewRetry))
			f.tellToolWaits(d, server, f.undecided(d.ID, server, changes[:batch]), "a review gave no usable answer. It is tried again later")
			return nil
		}
		changes = changes[batch:]
	}
	if len(changes) > 0 {
		f.tellToolWaits(d, server, changes, "")
	}
	return nil
}

func toolText(tool *mcp.Tool) string {
	raw, _ := json.Marshal(map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": tool.InputSchema})
	return string(raw)
}

// startToolReview counts a review before it runs, so a failing one counts too.
func (f *Factory) startToolReview(domainID, server, source string) (bool, error) {
	allowed := false
	err := f.changeMCPManifest(mcpManifestID(domainID, server), func(rec *mcpManifest) error {
		cutoff := clock.Format(f.Clock.Now().Add(-24 * time.Hour))
		var recent []string
		for _, at := range rec.ReviewRounds {
			if clock.After(at, cutoff) {
				recent = append(recent, at)
			}
		}
		if allowed = rec.Source == source && len(recent) < maxToolReviewRounds; allowed {
			recent = append(recent, f.Clock.NowISO())
		}
		rec.ReviewRounds = recent
		return nil
	})
	return allowed, err
}

func (f *Factory) reviewToolChanges(ctx context.Context, d model.Domain, server string, seen mcpManifest, changes []toolChange) error {
	briefs := make([]map[string]any, len(changes))
	for i, change := range changes {
		briefs[i] = change.brief
	}
	ctx, cancel := context.WithTimeout(ctx, toolReviewTime)
	defer cancel()
	parsed, err := f.askAboutRules(ctx, d, providers.RoleJudge, providers.PurposeReviewTools,
		map[string]any{"server": server, "changes": briefs}, f.activeRules(d))
	if err != nil {
		return err
	}
	decisions := map[string]mcpToolReview{}
	items, _ := parsed["decisions"].([]any)
	for _, item := range items {
		raw, _ := item.(map[string]any)
		id, _ := raw["id"].(string)
		approve, decided := raw["approve"].(bool)
		reason, _ := raw["reason"].(string)
		reason = strings.TrimSpace(untrusted.ScrubText(reason))
		if !decided || reason == "" {
			continue
		}
		if prior, twice := decisions[id]; twice {
			// Two answers about one tool: the refusal counts.
			approve = approve && prior.Approved
		}
		decisions[id] = mcpToolReview{Approved: approve, Reason: reason}
	}
	current, err := f.getDomain(d.ID)
	if err != nil {
		return err
	}
	if !agentsDecide(current) {
		return errors.New("people decide in this domain now")
	}
	var applied []mcpToolReview
	err = f.changeMCPManifest(mcpManifestID(d.ID, server), func(rec *mcpManifest) error {
		applied = nil
		if rec.Source != seen.Source {
			return errors.New("the server configuration changed during the review")
		}
		for _, change := range changes {
			name := change.tool.Name
			review, ok := decisions[change.id]
			last := rec.lastReview(name, change.digest)
			// A person who decided during the review comes first.
			if !ok || rec.Tools[name] != seen.Tools[name] || last != nil && !last.Approved {
				continue
			}
			review.Tool, review.Digest, review.By, review.At = name, change.digest, toolReviewer, f.Clock.NowISO()
			if review.Approved {
				review.PreviousDigest, review.Previous = rec.Tools[name], rec.definition(name)
				tool := change.tool
				rec.approveTool(name, change.digest, &tool)
				rec.ApprovedBy, rec.ApprovedAt = toolReviewer, review.At
			}
			rec.addReview(review)
			applied = append(applied, review)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, review := range applied {
		f.event("mcp_tool_review", map[string]any{
			"domain_id": d.ID, "server": server, "tool": review.Tool, "approved": review.Approved, "reason": review.Reason,
			"digest": review.Digest, "previous_digest": review.PreviousDigest, "actor_id": review.By,
		})
	}
	for _, change := range changes {
		if _, ok := decisions[change.id]; !ok {
			return errors.New("the review has no decision with a reason for every tool")
		}
	}
	return nil
}

// undecided leaves out the changes that a partial answer already settled.
func (f *Factory) undecided(domainID, server string, changes []toolChange) []toolChange {
	rec, err := store.GetTyped[mcpManifest](f.Store, mcpManifestKind, mcpManifestID(domainID, server))
	if err != nil {
		return changes
	}
	var out []toolChange
	for _, change := range changes {
		if rec.lastReview(change.tool.Name, change.digest) == nil {
			out = append(out, change)
		}
	}
	return out
}

// tellToolWaits tells the owner once per changed tool that it waits.
func (f *Factory) tellToolWaits(d model.Domain, server string, changes []toolChange, why string) {
	for _, change := range changes {
		id := "ntf-mcp-" + mcp.ManifestDigest(map[string]string{"domain": d.ID, "server": server, "tool": change.tool.Name, "digest": change.digest})[:24]
		if known, err := f.Store.Get("owner_notification", id); err != nil || known != nil {
			continue
		}
		body := fmt.Sprintf("The tool %q of MCP server %q is new or changed, and agents cannot use it until you approve it.", change.tool.Name, server)
		if why != "" {
			body += " No agent approved it because " + why + "."
		}
		note := model.OwnerNotification{
			ID: id, DomainID: d.ID, Kind: "mcp_tool", Title: "A changed tool waits for your approval", Body: body, RefID: server,
			Payload: map[string]any{"server": server, "tool": change.tool.Name, "digest": change.digest}, CreatedAt: f.Clock.NowISO(),
		}
		if f.save("owner_notification", note.ID, note) == nil {
			f.event("owner_notification", map[string]any{"id": note.ID, "kind": note.Kind, "domain_id": d.ID, "server": server})
		}
	}
}

// UndoMCPTool takes back an agent's approval of a changed tool. The definition
// it replaced is the approved one again, and no agent approves this change again.
func (f *Factory) UndoMCPTool(actorID, domainID, server, tool, reason string) error {
	if _, err := f.requirePolicyActor(actorID, "mcp"); err != nil {
		return err
	}
	var undone mcpToolReview
	err := f.changeMCPManifest(mcpManifestID(domainID, server), func(rec *mcpManifest) error {
		digest := rec.Tools[tool]
		last := rec.lastReview(tool, digest)
		if digest == "" || last == nil || !last.Approved || last.By != toolReviewer {
			return errNoAgentApproval
		}
		undone = *last
		rec.approveTool(tool, undone.PreviousDigest, undone.Previous)
		rec.ApprovedBy, rec.ApprovedAt = actorID, f.Clock.NowISO()
		rec.addReview(mcpToolReview{Tool: tool, Digest: digest, Reason: strings.TrimSpace(reason), By: actorID, At: f.Clock.NowISO()})
		return nil
	})
	if errors.Is(err, errNoToolManifest) || errors.Is(err, errNoAgentApproval) {
		return f.refuse("mcp", err.Error())
	}
	if err != nil {
		return err
	}
	f.event("mcp_tool_undo", map[string]any{
		"domain_id": domainID, "server": server, "tool": tool, "digest": undone.Digest,
		"restored_digest": undone.PreviousDigest, "reason": strings.TrimSpace(reason), "actor_id": actorID,
	})
	return nil
}
