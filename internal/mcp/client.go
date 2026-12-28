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

type Client struct {
	Transport string
	Command   []string
	URL       string
	HTTP      *http.Client
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	mu        sync.Mutex
	next      int
}

type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (c *Client) Connect(ctx context.Context) error {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if c.Transport == "stdio" {
		if len(c.Command) == 0 {
			return fmt.Errorf("stdio MCP server needs a command")
		}
		c.cmd = exec.CommandContext(ctx, c.Command[0], c.Command[1:]...)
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
		"clientInfo":      map[string]any{"name": "agent-factory", "version": "0.2.0"},
	})
	return err
}

func (c *Client) Close() error {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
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
	_ = json.Unmarshal(b, &parsed)
	return parsed.Tools, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (any, error) {
	return c.Call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

func (c *Client) Call(ctx context.Context, method string, params map[string]any) (any, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if c.Transport == "http" || c.Transport == "streamable-http" {
		return c.callHTTP(ctx, req)
	}
	return c.callStdio(req)
}

func (c *Client) callStdio(req map[string]any) (any, error) {
	body, _ := json.Marshal(req)
	msg := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	if _, err := io.WriteString(c.stdin, msg); err != nil {
		return nil, err
	}
	return readRPC(c.stdout)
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
			return envelope["result"], nil
		}
	}
	return nil, fmt.Errorf("empty streamable http response")
}
