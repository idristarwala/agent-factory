package engine_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestCorrectionKeepsSubmittedSKU(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	c := admitInlineSKU(t, f, d.ID, "sku-correct")
	if got := skuValue(t, f, c.ID); got != "ABC-12" {
		t.Fatalf("submitted sku=%v", got)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := skuValue(t, f, c.ID); got != "ABC-12" {
		t.Fatalf("observe replaced submitted sku with %v", got)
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
	fb, err := f.RecordFeedback(owner().ID, "sale price should stay 12", map[string]any{"case_id": c.ID}, c.ID, prop.ID, map[string]any{
		"sale_price": 12.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackApplied {
		t.Fatalf("correction outcome=%#v reason=%s", fb.Outcome, fb.OutcomeReason)
	}
	if got := skuValue(t, f, c.ID); got != "ABC-12" {
		t.Fatalf("correction changed sku from ABC-12 to %v", got)
	}
}

func TestReopenKeepsSubmittedSKU(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	c := admitInlineSKU(t, f, d.ID, "sku-reopen")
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
	if _, err := f.Reopen(c.ID, "needs another look"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := skuValue(t, f, c.ID); got != "ABC-12" {
		t.Fatalf("reopen changed sku from ABC-12 to %v", got)
	}
}

func TestAssessExcludesCasesWithMissingEvidence(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	origin := settleInlineSKU(t, f, d.ID, "sku-origin")
	kept := settleInlineSKU(t, f, d.ID, "sku-kept")
	missing := settleInlineSKU(t, f, d.ID, "sku-missing")
	wipeSKU(t, f, missing)

	lesson, err := f.CaptureLesson(d.ID, "Keep catalog sale prices aligned with the confirmed record", "owner", origin, map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	result, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{
		HeldOut: true, HeldOutCaseIDs: []string{kept, missing},
	})
	if err != nil {
		t.Fatal(err)
	}
	replay := asMapAny(result["replay_cases"])
	if _, ok := replay[missing]; ok {
		t.Fatalf("missing-evidence case was replayed: %#v", result)
	}
	if _, ok := replay[kept]; !ok {
		t.Fatalf("kept case missing from replay: %#v", result)
	}
	excluded := excludedIDs(result["excluded_missing_evidence"])
	if !excluded[missing] {
		t.Fatalf("missing-evidence case was not reported: %#v", result["excluded_missing_evidence"])
	}
}

func TestPreviewListsOnlyAnswersThatDifferWithAndWithoutLesson(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	origin := settleInlineSKU(t, f, d.ID, "sku-origin-preview")
	held := settleInlineSKU(t, f, d.ID, "sku-held-preview")
	lesson, err := f.CaptureLesson(d.ID, "Keep catalog sale prices aligned with the confirmed record", "owner", origin, map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, HeldOutCaseIDs: []string{held}}); err != nil {
		t.Fatal(err)
	}
	stored, err := f.Store.Get("lesson", lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	evidence := asMapAny(stored["evidence"])
	wrong := map[string]any{"sale_price": 9.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"}
	right := map[string]any{"sale_price": 12.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"}
	worse := map[string]any{"sale_price": 8.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"}
	evidence["replay_cases"] = map[string]any{
		"case-same-wrong": replayRow(wrong, wrong, right),
		"case-improved":   replayRow(wrong, right, right),
		"case-worsened":   replayRow(right, worse, right),
	}
	stored["evidence"] = evidence
	if err := f.Store.Put("lesson", lesson.ID, stored); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := stringIDs(preview["changed_settled_decisions"])
	if changed["case-same-wrong"] {
		t.Fatalf("unchanged wrong answer listed as changed: %#v", preview)
	}
	if !changed["case-improved"] || !changed["case-worsened"] {
		t.Fatalf("changed answers missing: %#v", preview)
	}
	outcomes := map[string]string{}
	for _, raw := range anyList(preview["changed_decisions"]) {
		row := asMapAny(raw)
		outcomes[fmt.Sprint(row["case_id"])] = fmt.Sprint(row["outcome"])
		if row["before"] == nil || row["after"] == nil {
			t.Fatalf("preview omitted before/after: %#v", row)
		}
	}
	if outcomes["case-improved"] != "improved" || outcomes["case-worsened"] != "worsened" {
		t.Fatalf("outcomes=%v preview=%#v", outcomes, preview)
	}
}

func admitInlineSKU(t *testing.T, f *engine.Factory, domainID, item string) model.Case {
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
	return c
}

func settleInlineSKU(t *testing.T, f *engine.Factory, domainID, item string) string {
	t.Helper()
	c := admitInlineSKU(t, f, domainID, item)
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

func skuValue(t *testing.T, f *engine.Factory, caseID string) any {
	t.Helper()
	raw, err := f.Store.Get("case", caseID)
	if err != nil || raw == nil {
		t.Fatalf("case %s: %v", caseID, err)
	}
	facts, err := f.SnapshotFacts(fmt.Sprint(raw["snapshot_id"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Name == "sku" {
			if fact.Status != model.EvidencePresent {
				return fact.Status
			}
			return fact.Value
		}
	}
	t.Fatalf("sku missing from %#v", facts)
	return nil
}

func wipeSKU(t *testing.T, f *engine.Factory, caseID string) {
	t.Helper()
	raw, err := f.Store.Get("case", caseID)
	if err != nil || raw == nil {
		t.Fatal(err)
	}
	facts, err := f.SnapshotFacts(fmt.Sprint(raw["snapshot_id"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Name != "sku" {
			continue
		}
		fact.Status = model.EvidenceUnknown
		fact.Value = nil
		if err := f.Store.Put("evidence", fact.ID, fact); err != nil {
			t.Fatal(err)
		}
	}
}

func replayRow(baseline, candidate, truth any) map[string]any {
	repeat := func(answer any) []any {
		return []any{answer, answer, answer, answer, answer}
	}
	return map[string]any{
		"ground_truth": truth, "baseline_answers": repeat(baseline), "candidate_answers": repeat(candidate),
	}
}

func asMapAny(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func anyList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func stringIDs(v any) map[string]bool {
	out := map[string]bool{}
	switch t := v.(type) {
	case []string:
		for _, id := range t {
			out[id] = true
		}
	case []any:
		for _, id := range t {
			out[fmt.Sprint(id)] = true
		}
	}
	return out
}

func excludedIDs(v any) map[string]bool {
	out := map[string]bool{}
	for _, raw := range anyList(v) {
		out[fmt.Sprint(asMapAny(raw)["case_id"])] = true
	}
	return out
}
