package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDiscoveryLimitFollowsTheDomain(t *testing.T) {
	policy := model.SwarmPolicy{MaxDiscoveryCostUSD: 7}
	for _, c := range []struct {
		unlimited   bool
		policy      model.SwarmPolicy
		asked, want float64
	}{
		{false, model.SwarmPolicy{}, 0, 2},
		{false, policy, 0, 7},
		{true, policy, 0, model.NoLimitUSD},
		{true, policy, 3, 3},
	} {
		if got := discoveryLimitUSD(model.Domain{UnlimitedSpending: c.unlimited}, c.policy, c.asked); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}
