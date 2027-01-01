package discovery

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// fakeHost is a discovery Host for tests that do not need a Factory.
type fakeHost struct {
	worker  providers.Provider
	steward providers.Provider
	tools   []Tool
	call    func(model.Domain, string, map[string]any) (any, error)
	rules   []string
	events  []map[string]any
}

func (h *fakeHost) WorkerProvider() providers.Provider {
	if h == nil {
		return nil
	}
	return h.worker
}

func (h *fakeHost) StewardProvider() providers.Provider {
	if h == nil {
		return nil
	}
	return h.steward
}

func (h *fakeHost) DiscoveryTools(model.Domain) []Tool {
	if h == nil {
		return nil
	}
	return h.tools
}

func (h *fakeHost) CallDiscoveryTool(d model.Domain, name string, args map[string]any) (any, error) {
	if h != nil && h.call != nil {
		return h.call(d, name, args)
	}
	return nil, errUnknownTool(name)
}

func (h *fakeHost) ActiveRuleStatements(string) []string {
	if h == nil {
		return nil
	}
	return h.rules
}

func (h *fakeHost) RecordEvent(kind string, payload map[string]any) {
	if h == nil {
		return
	}
	body := map[string]any{}
	for key, value := range payload {
		body[key] = value
	}
	body["kind"] = kind
	h.events = append(h.events, body)
}

type unknownToolError struct{ name string }

func (e unknownToolError) Error() string { return "unknown discovery tool " + e.name }

func errUnknownTool(name string) error { return unknownToolError{name: name} }

func loopWith(worker providers.Provider) *Loop {
	return &Loop{Host: &fakeHost{worker: worker}}
}
