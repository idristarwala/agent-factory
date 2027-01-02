package target

import "context"

// callTarget is a target whose calls take a context. A bound copy of it sends
// the trace of the case with every call, not only with Send.
type callTarget interface {
	Name() string
	Capabilities() Capabilities
	SupportsUndo() bool
	SendContext(ctx context.Context, key string, content, reliedOn map[string]any) SendResult
	readState(ctx context.Context) (map[string]any, error)
	lookup(ctx context.Context, key string) *SendResult
	remembers(ctx context.Context, key string) bool
	verify(ctx context.Context, key string, expected map[string]any) Readback
	undo(ctx context.Context, key string, content, prior map[string]any) SendResult
}

type bound struct {
	callTarget
	ctx context.Context
}

func (b bound) ReadState() (map[string]any, error) { return b.readState(b.ctx) }
func (b bound) Lookup(key string) *SendResult      { return b.lookup(b.ctx, key) }
func (b bound) Remembers(key string) bool          { return b.remembers(b.ctx, key) }
func (b bound) Send(key string, content, reliedOn map[string]any) SendResult {
	return b.SendContext(b.ctx, key, content, reliedOn)
}
func (b bound) Verify(key string, expected map[string]any) Readback {
	return b.verify(b.ctx, key, expected)
}
func (b bound) Undo(key string, content, prior map[string]any) SendResult {
	return b.undo(b.ctx, key, content, prior)
}

// WithContext returns a view of the target whose calls use ctx.
func (h *HTTP) WithContext(ctx context.Context) Target { return bound{h, ctx} }

func (h *HTTP) unbound() bound { return bound{h, context.Background()} }

func (h *HTTP) ReadState() (map[string]any, error) { return h.unbound().ReadState() }
func (h *HTTP) Lookup(key string) *SendResult      { return h.unbound().Lookup(key) }
func (h *HTTP) Remembers(key string) bool          { return h.unbound().Remembers(key) }
func (h *HTTP) Send(key string, content, reliedOn map[string]any) SendResult {
	return h.unbound().Send(key, content, reliedOn)
}
func (h *HTTP) Verify(key string, expected map[string]any) Readback {
	return h.unbound().Verify(key, expected)
}
func (h *HTTP) Undo(key string, content, prior map[string]any) SendResult {
	return h.unbound().Undo(key, content, prior)
}

// WithContext returns a view of the target whose calls use ctx.
func (m *MCP) WithContext(ctx context.Context) Target { return bound{m, ctx} }

func (m *MCP) unbound() bound { return bound{m, context.Background()} }

func (m *MCP) ReadState() (map[string]any, error) { return m.unbound().ReadState() }
func (m *MCP) Lookup(key string) *SendResult      { return m.unbound().Lookup(key) }
func (m *MCP) Remembers(key string) bool          { return m.unbound().Remembers(key) }
func (m *MCP) Send(key string, content, reliedOn map[string]any) SendResult {
	return m.unbound().Send(key, content, reliedOn)
}
func (m *MCP) Verify(key string, expected map[string]any) Readback {
	return m.unbound().Verify(key, expected)
}
func (m *MCP) Undo(key string, content, prior map[string]any) SendResult {
	return m.unbound().Undo(key, content, prior)
}
