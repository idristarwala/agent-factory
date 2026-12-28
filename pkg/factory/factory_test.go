package factory_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/pkg/factory"
	"github.com/idristarwala/agent-factory/pkg/source"
	"github.com/idristarwala/agent-factory/pkg/target"
)

type customTarget struct {
	name string
}

func (c customTarget) Name() string { return c.name }
func (c customTarget) Capabilities() target.Capabilities {
	return target.Capabilities{RemembersKey: true, CanLookup: true, ConditionalOnFacts: true}
}
func (c customTarget) ReadState() (map[string]any, error) { return map[string]any{"ready": true}, nil }
func (c customTarget) Send(key string, content, reliedOn map[string]any) target.SendResult {
	return target.SendResult{Applied: target.Bool(true), Proof: "custom applied " + key}
}
func (c customTarget) Lookup(key string) *target.SendResult {
	return &target.SendResult{Applied: target.Bool(true), Proof: "custom lookup"}
}
func (c customTarget) Remembers(key string) bool { return true }

func TestPublicFactoryRegistersCustomTarget(t *testing.T) {
	f, err := factory.Open(filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.RegisterSource("domain-1", source.NewMemory())
	f.RegisterTarget("custom", customTarget{name: "custom"})
	names := f.ListTargetNames()
	if len(names) != 1 || names[0] != "custom" {
		t.Fatalf("targets=%v", names)
	}
	f.UnregisterTarget("custom")
	if len(f.ListTargetNames()) != 0 {
		t.Fatalf("unregister left %v", f.ListTargetNames())
	}
}
