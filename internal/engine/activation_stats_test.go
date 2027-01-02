package engine

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openWave1(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "wave1.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineWave1(t *testing.T, f *Factory) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1),
		Discovery:        model.DiscoveryPolicy{MatchDimensions: []string{"period", "category"}, SliceKey: "store", MinControls: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestChanceSplitDoesNotActivateAndSkewStillSupports(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	lesson, err := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	lesson.State = model.LessonUnderAssessment
	base, cand := syntheticPairs(53, 47)
	pairs, err := learning.AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	applyNonRegressionVerdict(pairs, 3, 3, f.harmPolicy(d, lesson.Kind), harmCasesFrom(pairs))
	if pairs["verdict"] == "supports" || pairs["verdict"] == "passed_no_regressions" {
		t.Fatalf("53/47 verdict=%#v", pairs)
	}
	lesson.Evidence = pairs
	lesson.Evidence["replay"] = true
	lesson.Evidence["lesson_fingerprint"] = learning.LessonFingerprint(lesson)
	cfg, _ := f.getConfig(d.CurrentConfigurationID)
	lesson.Evidence["domain_fingerprint"] = learning.DomainFingerprint(d, cfg)
	lesson.Evidence["configuration_id"] = cfg.ID
	_ = f.save("lesson", lesson.ID, lesson)
	_ = f.save("activation_preview", lesson.ID, map[string]any{"source": "assessment", "changed_settled_decisions": []string{}})
	if _, err := f.ActivateLesson(lesson.ID, "owner-1", nil); err == nil {
		t.Fatal("53/47 must not activate")
	}

	strongLesson, _ := f.CaptureLesson(d.ID, "Strong complete parcels", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	strongLesson.State = model.LessonUnderAssessment
	base, cand = syntheticPairs(90, 10)
	strong, _ := learning.AssessPairs(base, cand, 5)
	if strong["verdict"] != "supports" {
		t.Fatalf("90/10 pairs=%#v", strong)
	}
}

func TestBoundedHarmLetsMinorRegressionPass(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	base, cand := syntheticPairs(180, 1)
	pairs, _ := learning.AssessPairs(base, cand, 5)
	applyNonRegressionVerdict(pairs, 181, 3, f.harmPolicy(d, model.LessonJudgment), harmCasesFrom(pairs))
	if pairs["verdict"] != learning.VerdictBoundedHarm {
		t.Fatalf("180/1 should pass bounded harm: %#v", pairs)
	}
	strict := true
	d.HarmPolicy.Strict = &strict
	applyNonRegressionVerdict(pairs, 181, 3, f.harmPolicy(d, model.LessonJudgment), harmCasesFrom(pairs))
	if pairs["verdict"] != "failed" {
		t.Fatalf("strict domain should veto: %#v", pairs)
	}
}

func TestInvalidPValueBlocksActivation(t *testing.T) {
	lesson := model.Lesson{Evidence: map[string]any{"verdict": "passed_no_regressions", "p_value": -0.2}}
	if reason := activationBlockReason(lesson); reason == "" {
		t.Fatal("invalid p-value must block activation")
	}
}

func TestHoldoutDiscoveryCannotConfirm(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	for i := 0; i < 12; i++ {
		c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: fmt.Sprintf("hold-%d", i), AutoAdvance: boolPtr(false), Metadata: map[string]any{"store": "a", "period": "w1", "category": "grocery"}})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Observe(c.ID, nil)
	}
	split, err := f.EnsureHoldoutSplit(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if split.DiscoverySize == 0 || split.ValidationSize == 0 {
		t.Fatalf("split=%#v", split)
	}
	visible, err := f.ListDiscoveryCases(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range visible {
		if split.Contains(learning.PartitionTest, c.ID) || split.Contains(learning.PartitionValidation, c.ID) {
			t.Fatalf("discovery listed holdout case %s", c.ID)
		}
	}
	if len(split.Test) > 0 {
		if _, err := f.GetDiscoveryCase(d.ID, split.Test[0]); err == nil {
			t.Fatal("discovery agent read the final test partition")
		}
	}
	lesson, _ := f.CaptureLesson(d.ID, "Pattern from many records", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	lesson.DiscoveryCaseIDs = append([]string{}, split.Discovery...)
	lesson.HoldoutSplitID = split.ID
	lesson.State = model.LessonUnderAssessment
	_ = f.save("lesson", lesson.ID, lesson)
	kept, audit, err := f.applyHoldout(lesson, append(append([]string{}, split.Discovery...), split.Validation...), AssessOptions{HeldOutCaseIDs: split.Discovery})
	if err == nil {
		t.Fatalf("caller discovery IDs should be refused, kept=%v audit=%v", kept, audit)
	}
	kept, audit, err = f.applyHoldout(lesson, append(append([]string{}, split.Discovery...), split.Validation...), AssessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range kept {
		if split.Contains(learning.PartitionDiscovery, id) {
			t.Fatalf("discovery id %s confirmed", id)
		}
	}
	if audit["snapshot_hash"] == "" || audit["split_id"] == "" {
		t.Fatalf("audit=%#v", audit)
	}
	_ = f.ConsumeHoldout(split.ID, lesson.ID, "revised after validation")
	_, audit, err = f.applyHoldout(lesson, split.Test, AssessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if audit["partition"] != learning.PartitionTest {
		t.Fatalf("reuse should consume validation: %#v", audit)
	}
}

func TestDiscoveryFamilyCorrectionAndMatchedControls(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	for i := 0; i < 12; i++ {
		_, _ = f.AdmitCase(AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("fam-a-%d", i), AutoAdvance: boolPtr(false),
			Metadata: map[string]any{"store": "store-a", "period": "w1", "category": "parts", "before": 5.0, "after": 12.0},
		})
		_, _ = f.AdmitCase(AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("fam-b-%d", i), AutoAdvance: boolPtr(false),
			Metadata: map[string]any{"store": "store-b", "period": "w1", "category": "parts", "before": 5.0, "after": 5.1},
		})
	}
	run, err := f.StartDiscoveryRun(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw := learning.BinomialTail(18, 20)
	if _, err := f.RecordHypothesis(run.ID, "winner", "tested", raw, "store-a", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if _, err := f.RecordHypothesis(run.ID, fmt.Sprintf("noise-%d", i), "abandoned", 0.4, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	closed, err := f.CloseDiscoveryRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if closed.FamilySize != 41 {
		t.Fatalf("family=%d", closed.FamilySize)
	}
	if closed.Hypotheses[0].AdjustedP <= closed.Hypotheses[0].RawP {
		t.Fatalf("adjusted p should rise with family size: %#v", closed.Hypotheses[0])
	}

	base, cand := syntheticPairs(18, 2)
	single, err := f.ValidatePattern(d.ID, "single predeclared", "store-a", "", nil, base, cand)
	if err != nil {
		t.Fatal(err)
	}
	many, err := f.ValidatePattern(d.ID, "winner", "store-a", run.ID, nil, base, cand)
	if err != nil {
		t.Fatal(err)
	}
	if many.HypothesisCount < 2 {
		t.Fatalf("expected family correction: %#v", many)
	}
	_ = single

	for i := 0; i < 6; i++ {
		_, _ = f.AdmitCase(AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("promo-a-%d", i), AutoAdvance: boolPtr(false),
			Metadata: map[string]any{"store": "store-a", "period": "promo", "category": "grocery", "before": 10.0, "after": 14.0},
		})
		_, _ = f.AdmitCase(AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("promo-b-%d", i), AutoAdvance: boolPtr(false),
			Metadata: map[string]any{"store": "store-b", "period": "promo", "category": "grocery", "before": 10.0, "after": 14.0},
		})
	}
	common, err := f.ValidatePattern(d.ID, "store-a promo", "store-a", "", nil, base, cand)
	if err != nil {
		t.Fatal(err)
	}
	if common.Match.Verdict == "supports" && common.Match.CommonShock {
		t.Fatalf("common shock confirmed: %#v", common.Match)
	}
	if common.Match.Limitation == "" && common.Verdict == "supports" {
		t.Fatalf("common shock should not confirm: %#v", common)
	}
}

func syntheticPairs(better, worse int) (map[string][]float64, map[string][]float64) {
	base := map[string][]float64{}
	cand := map[string][]float64{}
	add := func(id string, before, after float64) {
		base[id] = []float64{before, before, before, before, before}
		cand[id] = []float64{after, after, after, after, after}
	}
	for i := 0; i < better; i++ {
		add(fmt.Sprintf("b-%d", i), 0, 1)
	}
	for i := 0; i < worse; i++ {
		add(fmt.Sprintf("w-%d", i), 1, 0)
	}
	return base, cand
}

func boolPtr(v bool) *bool { return &v }
