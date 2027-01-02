package engine

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestCodeModeModuleDescriptionsMatchDir(t *testing.T) {
	refRe := regexp.MustCompile(`\b([a-z]+)\.([a-z0-9_]+)\b`)
	for _, desc := range codeModeModuleDescriptions() {
		res, err := codemode.EvalPure(context.Background(), fmt.Sprintf("result = dir(%s)", desc.name), nil, codemode.AnalyticsLimits())
		if err != nil {
			t.Fatalf("dir(%s) failed: %v", desc.name, err)
		}
		attrs := map[string]bool{}
		for _, item := range res.Value.(map[string]any)["result"].([]any) {
			if s, ok := item.(string); ok {
				attrs[s] = true
			}
		}
		matches := refRe.FindAllStringSubmatch(desc.purpose, -1)
		if len(matches) == 0 {
			t.Fatalf("module %s description %q names no functions", desc.name, desc.purpose)
		}
		for _, m := range matches {
			mod, fn := m[1], m[2]
			if mod != desc.name {
				t.Fatalf("module %s description references %s.%s", desc.name, mod, fn)
			}
			if !attrs[fn] {
				t.Fatalf("module %s description names %s.%s, which is not in dir(%s)", desc.name, mod, fn, desc.name)
			}
		}
	}
}
