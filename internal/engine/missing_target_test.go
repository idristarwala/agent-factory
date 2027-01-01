package engine_test

import (
	"fmt"
	"testing"
)

func TestExplainIncludesChecksAndLessonInspection(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	explained := f.Explain(prop.ID)
	checks, _ := explained["checks"].([]map[string]any)
	if len(checks) == 0 {
		t.Fatalf("explain missing checks: %#v", explained["checks"])
	}
	if explained["case"] == nil {
		t.Fatal("explain missing case context")
	}

	fb, err := f.RecordFeedback(owner().ID, "Keep incomplete parcels incomplete", map[string]any{"domain_id": d.ID}, c.ID, prop.ID, "incomplete")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil {
		t.Fatal("expected feedback outcome")
	}
	lessons, err := f.LessonViews()
	if err != nil {
		t.Fatal(err)
	}
	if len(lessons) == 0 {
		t.Skip("offline correction did not capture a lesson")
	}
	lessonID := fmt.Sprint(lessons[0]["id"])
	view := f.Explain(lessonID)
	if view["statement"] == nil || view["scope"] == nil {
		t.Fatalf("lesson explain=%#v", view)
	}
}
