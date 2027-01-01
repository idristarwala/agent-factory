package engine

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openEngineFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "waveb.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}
