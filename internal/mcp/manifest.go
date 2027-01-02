package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// ToolDigest is the SHA-256 of what a server says about one tool: its name,
// description, and input schema.
func ToolDigest(tool Tool) string {
	// A map encodes with sorted keys, so equal content gives equal bytes.
	return digestJSON(map[string]any{
		"name": tool.Name, "description": tool.Description, "input_schema": tool.InputSchema,
	})
}

// ToolDigests maps each tool name to its digest. The first tool of a repeated
// name wins, so a later duplicate cannot replace it.
func ToolDigests(tools []Tool) map[string]string {
	out := make(map[string]string, len(tools))
	for _, tool := range tools {
		if _, seen := out[tool.Name]; !seen {
			out[tool.Name] = ToolDigest(tool)
		}
	}
	return out
}

// ManifestDigest is one SHA-256 over every tool digest of a server.
func ManifestDigest(digests map[string]string) string { return digestJSON(digests) }

func digestJSON(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RefreshTools lists the tools again if the server said they changed. It
// reports false when nothing changed. A notice that arrives while the list is
// being read stays pending, and so does one whose list could not be read.
func (c *Client) RefreshTools(ctx context.Context) ([]Tool, bool, error) {
	if !c.ToolsChanged() {
		return nil, false, nil
	}
	c.ClearToolsChanged()
	tools, err := c.ListTools(ctx)
	if err != nil {
		c.mu.Lock()
		c.toolsDirty = true
		c.mu.Unlock()
		return nil, false, err
	}
	return tools, true, nil
}

// SourceDigest identifies a configured server by its URL and command, without
// keeping arguments that may hold a secret.
func SourceDigest(url string, command []string) string {
	return digestJSON(map[string]any{"url": url, "command": append([]string{}, command...)})
}
