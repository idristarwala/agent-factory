package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const DefaultCallTimeout = 15 * time.Second

type Client struct {
	Transport string
	Command   []string
	URL       string
	HTTP      *http.Client
	Timeout   time.Duration
	Dir       string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	mu        sync.Mutex
	next      int
	closed    bool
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
		c.HTTP = &http.Client{Timeout: timeout}
	}
	if c.Transport == "stdio" {
		if len(c.Command) == 0 {
			return fmt.Errorf("stdio MCP server needs a command")
		}
		c.cmd = exec.Command(c.Command[0], c.Command[1:]...)
		if c.Dir != "" {
			c.cmd.Dir = c.Dir
		}
		stdin, err := c.cmd.StdinPipe()
		if err != nil {
			return err
		}
		stdout, err := c.cmd.StdoutPipe()
		if err != nil {
			return err
		}
		c.stdin = stdin
		c.stdout = bufio.NewReader(stdout)
		if err := c.cmd.Start(); err != nil {
			return err
		}
	}
	_, err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "agent-factory", "version": "0.5.0"},
	})
	if err != nil {
		_ = c.Close()
		return err
	}
	return nil
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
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
	return nil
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
	return parsed.Tools, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	return c.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

func (c *Client) Notify(ctx context.Context, method string, params map[string]any) error {
	req := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		_, err := c.callHTTP(ctx, req)
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.stdin == nil {
		return fmt.Errorf("mcp client is closed")
	}
	body, _ := json.Marshal(req)
	msg := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	_, err := io.WriteString(c.stdin, msg)
	return err
}

func (c *Client) Call(ctx context.Context, method string, params map[string]any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.callTimeout())
		defer cancel()
	}
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		return c.callHTTP(ctx, req)
	}
	return c.callStdio(ctx, req)
}

func (c *Client) callTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return DefaultCallTimeout
}

func (c *Client) callStdio(ctx context.Context, req map[string]any) (any, error) {
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed || c.stdin == nil || c.stdout == nil {
			done <- result{err: fmt.Errorf("mcp client is closed")}
			return
		}
		body, _ := json.Marshal(req)
		msg := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
		if _, err := io.WriteString(c.stdin, msg); err != nil {
			done <- result{err: err}
			return
		}
		value, err := readRPC(c.stdout)
		done <- result{value: value, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case got := <-done:
		return got.value, got.err
	}
}

func (c *Client) callHTTP(ctx context.Context, req map[string]any) (any, error) {
	body, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if req["id"] == nil {
		return nil, nil
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return parseSSE(raw)
	}
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope["error"] != nil {
		return nil, fmt.Errorf("mcp error: %v", envelope["error"])
	}
	return envelope["result"], nil
}

func readRPC(r *bufio.Reader) (any, error) {
	var length int
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			fmt.Sscanf(line, "Content-Length: %d", &length)
			fmt.Sscanf(line, "content-length: %d", &length)
		}
	}
	if length <= 0 {
		return nil, fmt.Errorf("missing content length")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var envelope map[string]any
	if err := json.Unmarshal(buf, &envelope); err != nil {
		return nil, err
	}
	if envelope["error"] != nil {
		return nil, fmt.Errorf("mcp error: %v", envelope["error"])
	}
	return envelope["result"], nil
}

func parseSSE(raw []byte) (any, error) {
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "data:") {
			var envelope map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &envelope); err != nil {
				return nil, err
			}
			if envelope["error"] != nil {
				return nil, fmt.Errorf("mcp error: %v", envelope["error"])
			}
			return envelope["result"], nil
		}
	}
	return nil, fmt.Errorf("empty streamable http response")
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
