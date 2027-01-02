package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Resource is one MCP resource advertised by resources/list.
type Resource struct {
	URI         string         `json:"uri"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	MIMEType    string         `json:"mimeType,omitempty"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

// ResourceContents is one payload from resources/read.
type ResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// Prompt is one MCP prompt advertised by prompts/list.
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []map[string]any `json:"arguments,omitempty"`
}

func (c *Client) SubscribeResource(ctx context.Context, uri string) error {
	if strings.TrimSpace(uri) == "" {
		return fmt.Errorf("resource uri is required")
	}
	if c.methodUnsupported("resources/subscribe") {
		return methodNotFoundError("resources/subscribe")
	}
	_, err := c.Call(ctx, "resources/subscribe", map[string]any{"uri": uri})
	return err
}

func (c *Client) UnsubscribeResource(ctx context.Context, uri string) error {
	if strings.TrimSpace(uri) == "" {
		return fmt.Errorf("resource uri is required")
	}
	_, err := c.Call(ctx, "resources/unsubscribe", map[string]any{"uri": uri})
	return err
}

func (c *Client) ListResources(ctx context.Context) ([]Resource, error) {
	if !c.SupportsResources() {
		return nil, nil
	}
	raw, err := c.Call(ctx, "resources/list", map[string]any{})
	if err != nil {
		if IsMethodNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var parsed struct {
		Resources []Resource `json:"resources"`
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	return parsed.Resources, nil
}

func (c *Client) ReadResource(ctx context.Context, uri string) ([]ResourceContents, error) {
	if strings.TrimSpace(uri) == "" {
		return nil, fmt.Errorf("resource uri is required")
	}
	if c.methodUnsupported("resources/read") {
		return nil, methodNotFoundError("resources/read")
	}
	raw, err := c.Call(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Contents []ResourceContents `json:"contents"`
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	return parsed.Contents, nil
}

func (c *Client) ListPrompts(ctx context.Context) ([]Prompt, error) {
	if !c.SupportsPrompts() {
		return nil, nil
	}
	raw, err := c.Call(ctx, "prompts/list", map[string]any{})
	if err != nil {
		if IsMethodNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var parsed struct {
		Prompts []Prompt `json:"prompts"`
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	return parsed.Prompts, nil
}

func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]any) (any, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("prompt name is required")
	}
	if c.methodUnsupported("prompts/get") {
		return nil, methodNotFoundError("prompts/get")
	}
	if args == nil {
		args = map[string]any{}
	}
	return c.Call(ctx, "prompts/get", map[string]any{"name": name, "arguments": args})
}

// ResourceText concatenates text payloads from resources/read.
func ResourceText(contents []ResourceContents) string {
	var parts []string
	for _, item := range contents {
		if strings.TrimSpace(item.Text) != "" {
			parts = append(parts, item.Text)
			continue
		}
		if strings.TrimSpace(item.Blob) != "" {
			parts = append(parts, item.Blob)
		}
	}
	return strings.Join(parts, "\n")
}

func (c *Client) ResourcesChanged() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resourcesDirty
}

func (c *Client) ClearResourcesChanged() {
	c.mu.Lock()
	c.resourcesDirty = false
	c.mu.Unlock()
}

func (c *Client) markResourcesChanged() {
	c.mu.Lock()
	c.resourcesDirty = true
	cb := c.OnResourcesChanged
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (c *Client) ToolsChanged() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.toolsDirty
}

func (c *Client) ClearToolsChanged() {
	c.mu.Lock()
	c.toolsDirty = false
	c.mu.Unlock()
}

func (c *Client) markToolsChanged() {
	c.mu.Lock()
	c.toolsDirty = true
	cb := c.OnToolsChanged
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
}
