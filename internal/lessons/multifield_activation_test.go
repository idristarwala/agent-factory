package lessons_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestMultiFieldAssessAndPreviewActivation(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	origin := settlePriceCase(t, f, d.ID, "sku-origin")
	for i := 0; i < 6; i++ {
		settlePriceCase(t, f, d.ID, fmt.Sprintf("sku-held-%d", i))
	}
	lesson, err := f.CaptureLesson(d.ID, "Keep catalog sale prices aligned with the confirmed record", "owner", origin, map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["replay"] != true {
		t.Fatalf("expected replay assessment, got %#v", result)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if preview["lesson_id"] != lesson.ID {
		t.Fatalf("preview=%#v", preview)
	}
}

func settlePriceCase(t *testing.T, f *engine.Factory, domainID, item string) string {
	t.Helper()
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: domainID, ItemID: item, AutoAdvance: &auto,
		Evidence: []engine.InlineEvidence{{
			Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal,
		}},
	})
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	return c.ID
}
