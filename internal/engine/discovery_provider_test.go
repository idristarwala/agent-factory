package engine_test

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/idristarwala/agent-factory/internal/providers"
)

type recordingDiscoveryProvider struct {
	name    string
	calls   atomic.Int32
	handler func(n int, req providers.Request) (providers.Response, error)
	lastReq providers.Request
	schemas []map[string]any
}

func (p *recordingDiscoveryProvider) Name() string {
	if p.name == "" {
		return "recording-discovery"
	}
	return p.name
}

func (p *recordingDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" && req.Purpose != "discovery_critic" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	n := int(p.calls.Add(1))
	p.lastReq = req
	if req.JSONSchema != nil {
		p.schemas = append(p.schemas, req.JSONSchema)
	}
	if p.handler != nil {
		return p.handler(n, req)
	}
	return providers.Response{}, fmt.Errorf("no handler")
}
