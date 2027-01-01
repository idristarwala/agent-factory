package observe

import "testing"

func TestBudgetGuardStopsAtTheCap(t *testing.T) {
	g := NewBudgetGuard(1)
	if !g.Reserve(0.4) {
		t.Fatal("first reserve should fit")
	}
	g.Commit(0.4, 0.4)
	if g.Reserve(0.7) {
		t.Fatal("reserve past the cap should stop")
	}
	if g.Spent() != 0.4 {
		t.Fatalf("spent %v", g.Spent())
	}
}
