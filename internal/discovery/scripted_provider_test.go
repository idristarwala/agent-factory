package discovery

import (
	"context"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/providers"
)

type scriptedDiscoveryProvider struct {
	plan map[string]any
}

func (s scriptedDiscoveryProvider) Name() string { return "scripted-discovery" }

func (s scriptedDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	raw, _ := json.Marshal(s.plan)
	return providers.Response{Text: string(raw), Parsed: s.plan}, nil
}
