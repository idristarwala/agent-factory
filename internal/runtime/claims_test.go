package runtime

import (
	"fmt"
	"testing"
	"time"
)

func TestClaimsEndWithTheirWorkAndStaleOnesAreSwept(t *testing.T) {
	held := func(id string) bool {
		claimMu.Lock()
		defer claimMu.Unlock()
		_, ok := claims[id]
		return ok
	}
	NoteClaim("case-paused", "work-1")
	if !held("case-paused") {
		t.Fatal("the claim was not stored")
	}
	UnbindWorkContext("case-paused")
	if held("case-paused") {
		t.Fatal("the claim outlived its work")
	}

	claimMu.Lock()
	for i := range claimSweepSize {
		claims[fmt.Sprintf("stale-%d", i)] = claimNote{At: time.Now().Add(-2 * claimMaxAge)}
	}
	claimMu.Unlock()
	NoteClaim("case-new", "work-2")
	defer UnbindWorkContext("case-new")
	if held("stale-0") || !held("case-new") {
		t.Fatal("stale claims were not swept")
	}
}
