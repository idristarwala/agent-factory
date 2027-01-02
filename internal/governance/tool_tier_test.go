package governance

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestNotYetAliasWorksForOneTool(t *testing.T) {
	for _, tier := range []string{"not-yet", " not-yet ", "not_yet"} {
		d := model.Domain{TrustLadder: model.TrustLadderConfig{Enabled: true, Tools: map[string]string{"send": tier}}}
		if got := declaredToolTier(d, "send"); got != model.ToolTierNotYet {
			t.Errorf("tier %q became %q", tier, got)
		}
		if got := declaredToolTier(d, "other"); got != model.ToolTierAllowed {
			t.Errorf("another tool became %q", got)
		}
		d.TrustLadder = model.TrustLadderConfig{DefaultTier: tier}
		if got := declaredToolTier(d, "send"); got != model.ToolTierNotYet {
			t.Errorf("default tier %q became %q", tier, got)
		}
	}
}
