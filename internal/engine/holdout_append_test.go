package engine

import (
	"fmt"
	"testing"
)

func TestEnsureHoldoutSplitKeepsExistingAssignments(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	for i := 0; i < 12; i++ {
		c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: fmt.Sprintf("hold-%d", i), AutoAdvance: boolPtr(false)})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Observe(c.ID, nil)
	}
	first, err := f.EnsureHoldoutSplit(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "hold-new", AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Observe(c.ID, nil)
	second, err := f.EnsureHoldoutSplit(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for id, part := range first.Assignments {
		if second.Assignments[id] != part {
			t.Fatalf("case %s moved from %s to %s after a new admission", id, part, second.Assignments[id])
		}
	}
}
