package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

const DefaultCallTimeout = 15 * time.Second

const maxHTTPBody = 1 << 20

// maxStdioLine bounds one JSON-RPC message from a stdio server.
const maxStdioLine = 4 << 20

var errStdioLineTooLong = fmt.Errorf("mcp stdio message is larger than %d bytes", maxStdioLine)

const stderrRingSize = 8 << 10

type rpcResult struct {
	value any
	err   error
}

const maxStdioRestarts = 5

type Client struct {
	Transport          string
	Command            []string
	URL                string
	HTTP               *http.Client
	Timeout            time.Duration
	Dir                string
	Egress             egress.Policy
	Headers            map[string]string
	HeadersEnv         map[string]string
	Token              string
	TokenEnv           string
	RestrictEnv        bool
	OAuth              *OAuthConfig
	OnOAuthToken       func(access, refresh string, expiry time.Time)
	OnToolsChanged     func()
	OnResourcesChanged func()
	Env                []string
	InheritEnv         bool
	CommandPolicy      confine.CommandPolicy
	// OnCommandDecision receives the policy decision each time a stdio server is about to start.
	OnCommandDecision func(confine.CommandDecision)
	LeaseID           string
	LeaseToken        string
	LeaseProvider     string
	DropEnv           []string
	Broker            *secrets.TokenBroker
	cmd               *exec.Cmd
	stdin             io.WriteCloser
	stdout            *bufio.Reader
	stderr            *ringBuffer
	writeMu           sync.Mutex
	mu                sync.Mutex
	next              int
	closed            bool
	sessionID         string
	pending           map[int64]chan rpcResult
	crashed           bool
	stdioGen          uint64
	restarts          int
	toolsDirty        bool
	resourcesDirty    bool
	oauth             *oauthState
	listenCancel      context.CancelFunc
	serverCaps        map[string]any
	capsKnown         bool
	unsupported       map[string]bool
}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func (t *Tool) UnmarshalJSON(raw []byte) error {
	var parsed struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
		InputSnake  map[string]any `json:"input_schema"`
		Annotations map[string]any `json:"annotations"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	t.Name = parsed.Name
	t.Description = parsed.Description
	t.InputSchema = parsed.InputSchema
	if t.InputSchema == nil {
		t.InputSchema = parsed.InputSnake
	}
	t.Annotations = parsed.Annotations
	return nil
}

func (t Tool) ReadOnly() bool {
	if t.Annotations == nil {
		return false
	}
	switch v := t.Annotations["readOnlyHint"].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	default:
		return false
	}
}

func (c *Client) Connect(ctx context.Context) error {
	if c.HTTP == nil {
		timeout := c.callTimeout()
		c.HTTP = c.Egress.Client(timeout)
	}
	if c.Transport == "stdio" {
		if err := c.startStdio(); err != nil {
			return err
		}
	}
	raw, err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities": map[string]any{
			"roots":     map[string]any{"listChanged": false},
			"tools":     map[string]any{"listChanged": true},
			"resources": map[string]any{"listChanged": true},
			"prompts":   map[string]any{"listChanged": true},
		},
		"clientInfo": map[string]any{"name": "agent-factory", "version": "1.0.0"},
	})
	if err != nil {
		_ = c.Close()
		return err
	}
	c.rememberInitialize(raw)
	if err := c.Notify(ctx, "notifications/initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return err
	}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		c.startHTTPNotifyListen()
	}
	return nil
}

func (c *Client) startStdio() error {
	if len(c.Command) == 0 {
		return fmt.Errorf("stdio MCP server needs a command")
	}
	if err := c.enforceCommandPolicy(); err != nil {
		return err
	}
	cmd := exec.Command(c.Command[0], c.Command[1:]...)
	if c.Dir != "" {
		cmd.Dir = c.Dir
	}
	if c.InheritEnv {
		log.Printf("mcp stdio %s: inherit_env is set; the child receives the factory process environment", strings.Join(c.Command, " "))
	}
	cmd.Env = c.stdioEnviron()
	c.mu.Lock()
	c.cmd = cmd
	c.mu.Unlock()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	ring := newRingBuffer(stderrRingSize)
	c.mu.Lock()
	c.stdin = stdin
	c.stdout = bufio.NewReader(stdout)
	c.stderr = ring
	c.stdioGen++
	gen := c.stdioGen
	if c.pending == nil {
		c.pending = map[int64]chan rpcResult{}
	}
	c.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	c.mu.Lock()
	c.crashed = false
	c.mu.Unlock()
	go c.drainStderr(stderr, ring)
	go c.readStdout(gen)
	return nil
}

func (c *Client) Close() error {
	c.mu.Lock()
	broker, leaseID := c.Broker, c.LeaseID
	c.LeaseID = ""
	c.mu.Unlock()
	if broker != nil && leaseID != "" {
		broker.Revoke(leaseID)
	}
	c.deleteHTTPSession()
	c.mu.Lock()
	cancel := c.listenCancel
	c.listenCancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
	return nil
}

func (c *Client) deleteHTTPSession() {
	if c.Transport != "http" && c.Transport != "streamable-http" {
		return
	}
	c.mu.Lock()
	sessionID := c.sessionID
	url := c.URL
	client := c.HTTP
	closed := c.closed
	c.mu.Unlock()
	if closed || sessionID == "" || url == "" {
		return
	}
	if client == nil {
		client = c.Egress.Client(c.callTimeout())
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.callTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return
	}
	req.Header.Set("Mcp-Session-Id", sessionID)
	_ = c.applyHTTPAuth(ctx, req)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBody))
	_ = resp.Body.Close()
}

func (c *Client) closeLocked() {
	if c.closed {
		return
	}
	c.closed = true
	if c.stdin != nil {
		_ = c.stdin.Close()
		c.stdin = nil
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		c.cmd = nil
	}
	c.failPendingLocked(fmt.Errorf("mcp client is closed"))
}

func (c *Client) failPendingLocked(err error) {
	for id, ch := range c.pending {
		select {
		case ch <- rpcResult{err: err}:
		default:
		}
		delete(c.pending, id)
	}
}

// Ping checks that the MCP server still answers.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil {
		return fmt.Errorf("mcp client is missing")
	}
	_, err := c.Call(ctx, "ping", map[string]any{})
	if err == nil {
		return nil
	}
	_, listErr := c.ListTools(ctx)
	if listErr == nil {
		return nil
	}
	return err
}

func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	raw, err := c.Call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Tools []Tool `json:"tools"`
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	// A server calls a tool by name, so only the first of a repeated name counts.
	seen := make(map[string]bool, len(parsed.Tools))
	tools := make([]Tool, 0, len(parsed.Tools))
	for _, tool := range parsed.Tools {
		if !seen[tool.Name] {
			seen[tool.Name] = true
			tools = append(tools, tool)
		}
	}
	return tools, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	return c.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

func (c *Client) startHTTPNotifyListen() {
	c.mu.Lock()
	if c.listenCancel != nil || c.URL == "" {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.listenCancel = cancel
	c.mu.Unlock()
	go c.listenHTTPNotifications(ctx)
}

func (c *Client) listenHTTPNotifications(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		closed := c.closed
		url := c.URL
		sessionID := c.sessionID
		client := c.HTTP
		c.mu.Unlock()
		if closed || url == "" {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		if err := c.applyHTTPAuth(ctx, req); err != nil {
			return
		}
		if client == nil {
			client = c.streamClient()
		} else if client.Timeout > 0 {
			client = c.streamClient()
		}
		resp, err := client.Do(req)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
				continue
			}
		}
		if resp.StatusCode >= 400 || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBody))
			_ = resp.Body.Close()
			return
		}
		c.readNotifySSE(resp.Body)
		_ = resp.Body.Close()
	}
}

func (c *Client) readNotifySSE(r io.Reader) {
	reader := bufio.NewReader(io.LimitReader(r, maxHTTPBody))
	var data strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				if data.Len() > 0 {
					_, _, _ = c.parseSSEData(data.String(), nil)
					data.Reset()
				}
			} else if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(payload)
			}
		}
		if err != nil {
			if data.Len() > 0 {
				_, _, _ = c.parseSSEData(data.String(), nil)
			}
			return
		}
	}
}

func (c *Client) Notify(ctx context.Context, method string, params map[string]any) error {
	if err := c.ensureAlive(ctx); err != nil {
		return err
	}
	req := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		req["params"] = params
	}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		_, err := c.callHTTP(ctx, req)
		return err
	}
	return c.writeStdioNotify(method, params)
}

func (c *Client) Call(ctx context.Context, method string, params map[string]any) (any, error) {
	breaker := providers.DefaultBreaker(c.breakerName())
	if err := breaker.Allow(); err != nil {
		return nil, err
	}
	if c.methodUnsupported(method) {
		breaker.Success()
		return nil, methodNotFoundError(method)
	}
	value, err := c.callOnce(ctx, method, params)
	if err != nil {
		if IsMethodNotFound(err) && optionalCapabilityMethod(method) {
			c.markUnsupported(method)
			// The server answered. An unimplemented optional method is not a
			// transport or availability failure.
			breaker.Success()
			return nil, err
		}
		breaker.Failure()
		return nil, err
	}
	breaker.Success()
	return value, nil
}

func (c *Client) breakerName() string {
	if c == nil {
		return "mcp"
	}
	if c.URL != "" {
		return "mcp:" + c.URL
	}
	if len(c.Command) > 0 {
		return "mcp:" + strings.Join(c.Command, " ")
	}
	return "mcp"
}

func (c *Client) rememberInitialize(raw any) {
	if c == nil {
		return
	}
	doc, _ := raw.(map[string]any)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unsupported = map[string]bool{}
	c.serverCaps = nil
	c.capsKnown = false
	if doc == nil {
		return
	}
	caps, ok := doc["capabilities"].(map[string]any)
	if !ok {
		return
	}
	c.capsKnown = true
	c.serverCaps = caps
	if _, has := caps["resources"]; !has {
		c.unsupported["resources/list"] = true
		c.unsupported["resources/read"] = true
		c.unsupported["resources/subscribe"] = true
		c.unsupported["resources/unsubscribe"] = true
		c.unsupported["resources/templates/list"] = true
	}
	if _, has := caps["prompts"]; !has {
		c.unsupported["prompts/list"] = true
		c.unsupported["prompts/get"] = true
	}
}

func (c *Client) methodUnsupported(method string) bool {
	if c == nil || method == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unsupported[method]
}

func (c *Client) markUnsupported(method string) {
	if c == nil || method == "" {
		return
	}
	c.mu.Lock()
	if c.unsupported == nil {
		c.unsupported = map[string]bool{}
	}
	c.unsupported[method] = true
	c.mu.Unlock()
}

// SupportsResources reports whether the server advertised or has not yet
// refused MCP resources. Unknown capability maps still probe once.
func (c *Client) SupportsResources() bool {
	if c == nil {
		return false
	}
	return !c.methodUnsupported("resources/list")
}

// SupportsPrompts reports whether the server advertised or has not yet
// refused MCP prompts.
func (c *Client) SupportsPrompts() bool {
	if c == nil {
		return false
	}
	return !c.methodUnsupported("prompts/list")
}

func (c *Client) enforceCommandPolicy() error {
	if c == nil || len(c.Command) == 0 {
		return nil
	}
	policy := c.CommandPolicy
	var decision confine.CommandDecision
	var err error
	if policy.Default == "" && len(policy.Rules) == 0 {
		decision = confine.CommandDecision{
			Action: confine.CmdAllow, Commands: c.Command[:1], Reason: "no command policy is set",
		}
	} else {
		decision, err = policy.EvaluateArgs(c.Command)
	}
	if err == nil && decision.Action != confine.CmdAllow {
		// Nobody can be asked while a server starts, so "ask" does not start it.
		err = fmt.Errorf("mcp server needs approval to start, and there is no one to ask: %s", decision.Reason)
		decision.Action = confine.CmdDeny
		decision.Reason = err.Error()
	}
	if c.OnCommandDecision != nil {
		c.OnCommandDecision(decision)
	}
	return err
}

func (c *Client) callOnce(ctx context.Context, method string, params map[string]any) (out any, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.callTimeout())
		defer cancel()
	}
	if err := c.ensureAlive(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	ctx, span := c.startCall(ctx, method, params)
	defer func() { endCall(span, out, err) }()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": withTraceMeta(ctx, method, params)}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		value, err := c.callHTTP(ctx, req)
		if err != nil && c.OAuth != nil && strings.Contains(err.Error(), "mcp http status 401") {
			if _, refreshErr := c.oauthAccessToken(ctx, true); refreshErr == nil {
				return c.callHTTP(ctx, req)
			}
		}
		return value, err
	}
	value, err := c.callStdio(ctx, req)
	if err != nil && c.crashedStdio() {
		if restartErr := c.restartStdio(ctx); restartErr != nil {
			return nil, restartErr
		}
		c.mu.Lock()
		c.next++
		id = c.next
		c.mu.Unlock()
		req["id"] = id
		return c.callStdio(ctx, req)
	}
	return value, err
}

func (c *Client) crashedStdio() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Transport == "stdio" && c.crashed && !c.closed
}

// StdioCrashed reports whether the current stdio process has exited.
func (c *Client) StdioCrashed() bool {
	return c.crashedStdio()
}

func (c *Client) ensureAlive(ctx context.Context) error {
	c.mu.Lock()
	closed := c.closed
	crashed := c.crashed
	transport := c.Transport
	c.mu.Unlock()
	if closed {
		return fmt.Errorf("mcp client is closed")
	}
	if transport == "stdio" && crashed {
		return c.restartStdio(ctx)
	}
	return nil
}

func (c *Client) restartStdio(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("mcp client is closed")
	}
	if c.restarts >= maxStdioRestarts {
		c.mu.Unlock()
		return fmt.Errorf("mcp stdio server crashed too many times")
	}
	c.restarts++
	if c.stdin != nil {
		_ = c.stdin.Close()
		c.stdin = nil
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		c.cmd = nil
	}
	c.stdout = nil
	c.failPendingLocked(fmt.Errorf("mcp stdio server crashed"))
	c.crashed = false
	c.mu.Unlock()
	if err := c.startStdio(); err != nil {
		c.mu.Lock()
		c.crashed = true
		c.mu.Unlock()
		return err
	}
	raw, err := c.callStdio(ctx, map[string]any{
		"jsonrpc": "2.0", "id": c.nextID(), "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"clientInfo":      map[string]any{"name": "agent-factory", "version": "1.0.0"},
		},
	})
	if err != nil {
		return err
	}
	c.rememberInitialize(raw)
	// Write initialized on the new process directly. Notify would call
	// ensureAlive and could nest another restart if a stale reader raced.
	return c.writeStdioNotify("notifications/initialized", map[string]any{})
}

func (c *Client) writeStdioNotify(method string, params map[string]any) error {
	req := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		req["params"] = params
	}
	c.mu.Lock()
	closed := c.closed || c.stdin == nil
	stdin := c.stdin
	c.mu.Unlock()
	if closed {
		return fmt.Errorf("mcp client is closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeStdioMessage(stdin, req)
}

func (c *Client) nextID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	return c.next
}

func (c *Client) callTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return DefaultCallTimeout
}

func (c *Client) streamClient() *http.Client {
	client := c.Egress.Client(c.callTimeout())
	client.Timeout = 0
	return client
}

func (c *Client) callStdio(ctx context.Context, req map[string]any) (any, error) {
	id, ok := rpcIDInt(req["id"])
	if !ok {
		return nil, fmt.Errorf("mcp request id must be an integer")
	}
	ch := make(chan rpcResult, 1)
	c.mu.Lock()
	if c.closed || c.stdin == nil {
		c.mu.Unlock()
		return nil, fmt.Errorf("mcp client is closed")
	}
	if c.crashed {
		c.mu.Unlock()
		return nil, fmt.Errorf("mcp stdio server crashed")
	}
	if c.pending == nil {
		c.pending = map[int64]chan rpcResult{}
	}
	c.pending[id] = ch
	stdin := c.stdin
	c.mu.Unlock()

	c.writeMu.Lock()
	err := writeStdioMessage(stdin, req)
	c.writeMu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		// A write can fail before the reader observes EOF. Mark the stdio
		// process crashed so the caller restarts instead of surfacing a pipe error.
		if !c.closed {
			c.crashed = true
		}
		c.mu.Unlock()
		return nil, err
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case got := <-ch:
		return got.value, got.err
	}
}

// readStdioLine reads one message of at most maxStdioLine bytes.
func readStdioLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > maxStdioLine {
			if err == nil {
				// The newline is already consumed, so there is no rest to skip.
				_ = r.UnreadByte()
			}
			return nil, errStdioLineTooLong
		}
		line = append(line, chunk...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func discardLine(r *bufio.Reader) error {
	for {
		_, err := r.ReadSlice('\n')
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

func (c *Client) readStdout(gen uint64) {
	for {
		c.mu.Lock()
		stdout := c.stdout
		closed := c.closed
		stderr := c.stderr
		current := c.stdioGen
		c.mu.Unlock()
		if stdout == nil || closed || current != gen {
			return
		}
		line, err := readStdioLine(stdout)
		if errors.Is(err, errStdioLineTooLong) {
			// The reply that was too long cannot be matched to a request.
			c.mu.Lock()
			if c.stdioGen == gen {
				c.failPendingLocked(err)
			}
			c.mu.Unlock()
			if err = discardLine(stdout); err == nil {
				continue
			}
			line = nil
		}
		if err != nil && len(bytes.TrimSpace(line)) == 0 {
			c.mu.Lock()
			if !c.closed && c.stdioGen == gen {
				c.crashed = true
				c.failPendingLocked(stdioReadError(stderr, err))
			}
			c.mu.Unlock()
			return
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			if err != nil {
				c.mu.Lock()
				if c.stdioGen == gen {
					c.failPendingLocked(stdioReadError(stderr, err))
				}
				c.mu.Unlock()
				return
			}
			continue
		}
		var envelope map[string]any
		if jsonErr := json.Unmarshal(line, &envelope); jsonErr != nil {
			log.Printf("mcp stdio: ignore invalid json: %v", jsonErr)
			if err != nil {
				c.mu.Lock()
				if c.stdioGen == gen {
					c.failPendingLocked(stdioReadError(stderr, err))
				}
				c.mu.Unlock()
				return
			}
			continue
		}
		c.mu.Lock()
		stale := c.stdioGen != gen
		c.mu.Unlock()
		if stale {
			return
		}
		method, _ := envelope["method"].(string)
		if method == "ping" {
			_ = c.replyPing(envelope["id"])
			continue
		}
		if method == "notifications/tools/list_changed" {
			c.markToolsChanged()
			continue
		}
		if method == "notifications/resources/list_changed" || method == "notifications/resources/updated" {
			c.markResourcesChanged()
			continue
		}
		if strings.HasPrefix(method, "notifications/") {
			log.Printf("mcp stdio: ignore %s", method)
			continue
		}
		if envelope["id"] == nil && method != "" {
			log.Printf("mcp stdio: ignore server request %s", method)
			continue
		}
		id, ok := rpcIDInt(envelope["id"])
		if !ok {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch == nil {
			continue
		}
		if envelope["error"] != nil {
			ch <- rpcResult{err: rpcErrorFrom(envelope["error"])}
			continue
		}
		ch <- rpcResult{value: envelope["result"]}
	}
}

func (c *Client) replyPing(id any) error {
	c.mu.Lock()
	stdin := c.stdin
	closed := c.closed
	c.mu.Unlock()
	if closed || stdin == nil {
		return fmt.Errorf("mcp client is closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeStdioMessage(stdin, map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
}

func (c *Client) drainStderr(r io.Reader, ring *ringBuffer) {
	buf := make([]byte, 1024)
	for {
		n, err := r.Read(buf)
		if n > 0 && ring != nil {
			ring.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func stdioReadError(stderr *ringBuffer, err error) error {
	if stderr != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return fmt.Errorf("%v: %s", err, text)
		}
	}
	return err
}

func (c *Client) Stderr() string {
	c.mu.Lock()
	stderr := c.stderr
	c.mu.Unlock()
	if stderr == nil {
		return ""
	}
	return stderr.String()
}

func writeStdioMessage(w io.Writer, req map[string]any) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if bytes.Contains(body, []byte{'\n'}) {
		return fmt.Errorf("mcp stdio messages must not contain embedded newlines")
	}
	_, err = w.Write(append(body, '\n'))
	return err
}

func (c *Client) callHTTP(ctx context.Context, req map[string]any) (any, error) {
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	obs.InjectRequestBaggage(httpReq)
	c.mu.Lock()
	sessionID := c.sessionID
	c.mu.Unlock()
	if sessionID != "" {
		httpReq.Header.Set("Mcp-Session-Id", sessionID)
	}
	if err := c.applyHTTPAuth(ctx, httpReq); err != nil {
		return nil, err
	}
	client := c.HTTP
	if client == nil {
		client = c.Egress.Client(c.callTimeout())
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.mu.Lock()
		c.sessionID = sid
		c.mu.Unlock()
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
		snippet := strings.TrimSpace(string(raw))
		if snippet == "" {
			return nil, fmt.Errorf("mcp http status %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("mcp http status %d: %s", resp.StatusCode, snippet)
	}
	if req["id"] == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBody))
		return nil, nil
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return c.readSSE(resp.Body, req["id"])
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	if err != nil {
		return nil, err
	}
	return parseRPCEnvelope(raw)
}

func parseRPCEnvelope(raw []byte) (any, error) {
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope["error"] != nil {
		return nil, rpcErrorFrom(envelope["error"])
	}
	return envelope["result"], nil
}

func (c *Client) readSSE(r io.Reader, wantID any) (any, error) {
	reader := bufio.NewReader(io.LimitReader(r, maxHTTPBody))
	var data strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				if data.Len() > 0 {
					value, matched, parseErr := c.parseSSEData(data.String(), wantID)
					data.Reset()
					if parseErr != nil {
						return nil, parseErr
					}
					if matched {
						return value, nil
					}
				}
			} else if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(payload)
			}
		}
		if err != nil {
			if data.Len() > 0 {
				value, matched, parseErr := c.parseSSEData(data.String(), wantID)
				if parseErr != nil {
					return nil, parseErr
				}
				if matched {
					return value, nil
				}
			}
			if err == io.EOF {
				return nil, fmt.Errorf("empty streamable http response")
			}
			return nil, err
		}
	}
}

func (c *Client) parseSSEData(raw string, wantID any) (any, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, nil
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return nil, false, err
	}
	if envelope["id"] == nil && envelope["method"] != nil {
		if method, _ := envelope["method"].(string); method == "notifications/tools/list_changed" {
			c.markToolsChanged()
		} else if method == "notifications/resources/list_changed" || method == "notifications/resources/updated" {
			c.markResourcesChanged()
		}
		return nil, false, nil
	}
	if wantID != nil && envelope["id"] != nil && !rpcIDsEqual(envelope["id"], wantID) {
		return nil, false, nil
	}
	if envelope["error"] != nil {
		return nil, true, rpcErrorFrom(envelope["error"])
	}
	return envelope["result"], true, nil
}

func rpcIDsEqual(a, b any) bool {
	return fmt.Sprint(normalizeRPCID(a)) == fmt.Sprint(normalizeRPCID(b))
}

func rpcIDInt(v any) (int64, bool) {
	switch t := normalizeRPCID(v).(type) {
	case int64:
		return t, true
	case int:
		return int64(t), true
	default:
		return 0, false
	}
}

func normalizeRPCID(v any) any {
	switch t := v.(type) {
	case float64:
		if t == float64(int64(t)) {
			return int64(t)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		return t.String()
	case int:
		return int64(t)
	case int64:
		return t
	default:
		return v
	}
}

type ringBuffer struct {
	mu   sync.Mutex
	buf  []byte
	max  int
	full bool
	pos  int
}

func newRingBuffer(max int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, 0, max), max: max}
}

func (r *ringBuffer) Write(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range p {
		if len(r.buf) < r.max {
			r.buf = append(r.buf, b)
			continue
		}
		r.full = true
		r.buf[r.pos] = b
		r.pos = (r.pos + 1) % r.max
	}
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		return string(r.buf)
	}
	out := make([]byte, 0, r.max)
	out = append(out, r.buf[r.pos:]...)
	out = append(out, r.buf[:r.pos]...)
	return string(out)
}

func FormatToolResult(raw any) (text string, isError bool) {
	if raw == nil {
		return "", false
	}
	doc, ok := raw.(map[string]any)
	if !ok {
		b, err := json.Marshal(raw)
		if err != nil {
			return fmt.Sprint(raw), false
		}
		return string(b), false
	}
	if flag, ok := doc["isError"].(bool); ok {
		isError = flag
	}
	if content, ok := doc["content"].([]any); ok {
		var parts []string
		for _, item := range content {
			part, _ := item.(map[string]any)
			if part == nil {
				continue
			}
			if textPart, ok := part["text"].(string); ok && textPart != "" {
				parts = append(parts, textPart)
				continue
			}
			b, _ := json.Marshal(part)
			parts = append(parts, string(b))
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n"), isError
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return fmt.Sprint(raw), isError
	}
	return string(b), isError
}
