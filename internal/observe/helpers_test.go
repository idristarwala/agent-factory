package observe

import "testing"

func TestBudgetGuardStopsAtTheCap(t *testing.T) {
	g := NewBudgetGuard(1)
	if !g.Reserve(0.4) {
		t.Fatal("first reserve should fit")
	}
	g.Commit(0.4, 0.4)
	if g.Spent() != 0.4 {
		t.Fatalf("spent %v", g.Spent())
	}
	if g.Remaining() < 0.59 || g.Remaining() > 0.61 {
		t.Fatalf("remaining %v", g.Remaining())
	}
	if !g.Reserve(0.2) {
		t.Fatal("second reserve should fit")
	}
	g.Release(0.2)
	stopped, reason := g.Stopped()
	if stopped {
		t.Fatalf("guard stopped early: %s", reason)
	}
	if g.Reserve(0.7) {
		t.Fatal("reserve past the cap should stop")
	}
}
