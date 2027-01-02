package target

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/mcp"
)

// MCP is an action target that applies approved changes through an MCP tool.
type MCP struct {
	N          string
	Tool       string
	StateTool  string
	LookupTool string
	UndoTool   string
	client     *mcp.Client
	mu         sync.Mutex
	opts       Options
	source     string
	pins       map[string]string
	cache      *tenantCache
}

// MCPConfig constructs an MCP action target.
type MCPConfig struct {
	Name           string
	Transport      string
	Command        string
	Args           []string
	URL            string
	Tool           string
	StateTool      string
	LookupTool     string
	UndoTool       string
	TimeoutSeconds float64
	// Options supplies the egress policy, stored tool manifests, and audit log.
	Options Options
}

// NewMCP connects to the configured MCP server. Stdio commands are allowed
// because this constructor is used only from operator-controlled configuration.
func NewMCP(cfg MCPConfig) (*MCP, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, fmt.Errorf("MCP action target needs a name")
	}
	if strings.TrimSpace(cfg.Tool) == "" {
		return nil, fmt.Errorf("MCP action target %s needs a tool name", cfg.Name)
	}
	transport := strings.TrimSpace(cfg.Transport)
	if transport == "" {
		if strings.TrimSpace(cfg.URL) != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	policy := egress.FromEnv()
	if cfg.Options.Egress != nil {
		policy = *cfg.Options.Egress
	}
	client := &mcp.Client{Transport: transport, URL: cfg.URL, Egress: policy}
	if cfg.TimeoutSeconds > 0 {
		client.Timeout = time.Duration(cfg.TimeoutSeconds * float64(time.Second))
	}
	if transport == "stdio" {
		fields := strings.Fields(cfg.Command)
		if len(cfg.Args) > 0 {
			fields = append(fields, cfg.Args...)
		}
		if len(fields) == 0 {
			return nil, fmt.Errorf("MCP action target %s needs a command or URL", cfg.Name)
		}
		client.Command = fields
	} else if err := validateHTTPURL(cfg.URL); err != nil {
		return nil, fmt.Errorf("MCP action target %s: %w", cfg.Name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientTimeout(client))
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		return nil, fmt.Errorf("MCP action target %s: %w", cfg.Name, err)
	}
	out := &MCP{
		N: cfg.Name, Tool: cfg.Tool, StateTool: cfg.StateTool, LookupTool: cfg.LookupTool, UndoTool: cfg.UndoTool,
		client: client, cache: newTenantCache(), opts: cfg.Options,
	}
	if err := out.pin(ctx, mcp.SourceDigest(cfg.URL, client.Command)); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("MCP action target %s tools: %w", cfg.Name, err)
	}
	return out, nil
}

func (m *MCP) Name() string { return m.N }

func (m *MCP) Capabilities() Capabilities {
	lookup := m.LookupTool != ""
	return Capabilities{
		RemembersKey:        lookup,
		CanLookup:           lookup,
		ConditionalOnFacts:  true,
		LongestDelaySeconds: 5,
		SupportsUndo:        m.UndoTool != "",
	}
}

func (m *MCP) SupportsUndo() bool { return m.UndoTool != "" }

func (m *MCP) Verify(key string, expected map[string]any) Readback {
	return m.VerifyContext(context.Background(), key, expected)
}

func (m *MCP) VerifyContext(ctx context.Context, key string, expected map[string]any) Readback {
	if m.StateTool == "" {
		return Readback{State: "still_waiting", Note: readbackUnconfigured}
	}
	state, err := m.ReadStateContext(ctx)
	if err != nil {
		return Readback{State: "still_waiting", Note: "target state cannot be read", Err: err.Error()}
	}
	if contentMatchesMCP(state, expected) {
		return Readback{State: "matched", Observed: state, Note: "readback matches the delivered change"}
	}
	found := m.LookupContext(ctx, key)
	if found != nil && found.Applied == nil {
		return Readback{State: "still_waiting", Observed: state, Note: firstNonEmpty(found.Proof, "not visible yet")}
	}
	return Readback{State: "not_matched", Observed: state, Note: "readback differs from the delivered change"}
}

func (m *MCP) Undo(key string, content, prior map[string]any) SendResult {
	return m.UndoContext(context.Background(), key, content, prior)
}

func (m *MCP) UndoContext(ctx context.Context, key string, content, prior map[string]any) SendResult {
	if m.UndoTool == "" {
		return SendResult{Applied: Bool(false), Proof: "target does not support undo"}
	}
	if err := m.checkTools(ctx); err != nil {
		return SendResult{Applied: Bool(false), Proof: err.Error()}
	}
	raw, err := m.call(ctx, m.UndoTool, map[string]any{"key": key, "content": content, "prior_state": prior})
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	result := resultFromMCP(raw)
	if result.Applied != nil && *result.Applied {
		m.cache.forgetApplied(tenantFrom(ctx), key)
	}
	return result
}

func contentMatchesMCP(observed, expected map[string]any) bool {
	return valuesMatch(observed, expected)
}

func (m *MCP) ReadState() (map[string]any, error) {
	return m.ReadStateContext(context.Background())
}

func (m *MCP) ReadStateContext(ctx context.Context) (map[string]any, error) {
	if m.StateTool == "" {
		return nil, fmt.Errorf("target state tool is not configured")
	}
	raw, err := m.call(ctx, m.StateTool, map[string]any{})
	if err != nil {
		return nil, err
	}
	return asObject(raw), nil
}

func (m *MCP) Send(key string, content, reliedOn map[string]any) SendResult {
	return m.SendContext(context.Background(), key, content, reliedOn)
}

func (m *MCP) SendContext(ctx context.Context, key string, content, reliedOn map[string]any) SendResult {
	tenant := tenantFrom(ctx)
	if prev, ok := m.cache.lookupApplied(tenant, key); ok {
		return prev
	}
	if err := m.checkTools(ctx); err != nil {
		return SendResult{Applied: Bool(false), Proof: err.Error()}
	}
	raw, err := m.call(ctx, m.Tool, map[string]any{"key": key, "content": content, "relied_on": reliedOn})
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	result := resultFromMCP(raw)
	if result.Applied != nil && *result.Applied {
		m.cache.rememberApplied(tenant, key, result)
	}
	return result
}

func (m *MCP) Lookup(key string) *SendResult {
	return m.LookupContext(context.Background(), key)
}

func (m *MCP) LookupContext(ctx context.Context, key string) *SendResult {
	tenant := tenantFrom(ctx)
	if m.LookupTool == "" {
		if prev, ok := m.cache.lookupApplied(tenant, key); ok {
			copied := prev
			return &copied
		}
		return &SendResult{Proof: "not found"}
	}
	raw, err := m.call(ctx, m.LookupTool, map[string]any{"key": key})
	if err != nil {
		return &SendResult{Proof: "not found yet"}
	}
	result := resultFromMCP(raw)
	return &result
}

func (m *MCP) Remembers(key string) bool {
	return m.RemembersContext(context.Background(), key)
}

func (m *MCP) RemembersContext(ctx context.Context, key string) bool {
	if _, ok := m.cache.lookupApplied(tenantFrom(ctx), key); ok {
		return true
	}
	found := m.LookupContext(ctx, key)
	return found != nil && found.Applied != nil && *found.Applied
}

// Close disconnects the MCP client.
func (m *MCP) Close() error {
	if m.client == nil {
		return nil
	}
	return m.client.Close()
}

func (m *MCP) call(ctx context.Context, tool string, args map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, clientTimeout(m.client))
	defer cancel()
	return m.client.CallTool(ctx, tool, args)
}

func resultFromMCP(raw any) SendResult {
	text, isError := mcp.FormatToolResult(raw)
	if isError {
		return SendResult{Applied: Bool(false), Proof: firstNonEmpty(text, "target refused")}
	}
	var parsed struct {
		Applied *bool  `json:"applied"`
		Proof   string `json:"proof"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err == nil && parsed.Applied != nil {
		proof := parsed.Proof
		if proof == "" {
			if *parsed.Applied {
				proof = "applied"
			} else {
				proof = "target refused"
			}
		}
		return SendResult{Applied: parsed.Applied, Proof: proof}
	}
	if obj := asObject(raw); obj != nil {
		if applied, ok := obj["applied"].(bool); ok {
			proof, _ := obj["proof"].(string)
			if proof == "" {
				if applied {
					proof = "applied"
				} else {
					proof = "target refused"
				}
			}
			return SendResult{Applied: Bool(applied), Proof: proof}
		}
	}
	return SendResult{Applied: Bool(true), Proof: firstNonEmpty(text, "applied")}
}

func asObject(raw any) map[string]any {
	if raw == nil {
		return map[string]any{}
	}
	if obj, ok := raw.(map[string]any); ok {
		if nested, ok := obj["structuredContent"].(map[string]any); ok {
			return nested
		}
		text, _ := mcp.FormatToolResult(raw)
		var parsed map[string]any
		if json.Unmarshal([]byte(text), &parsed) == nil {
			return parsed
		}
		return obj
	}
	return map[string]any{}
}

func clientTimeout(client *mcp.Client) time.Duration {
	if client != nil && client.Timeout > 0 {
		return client.Timeout
	}
	return mcp.DefaultCallTimeout
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
