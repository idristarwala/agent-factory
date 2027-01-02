package engine

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

// goodScores stores results good enough for a promotion.
func goodScores(t *testing.T, f *Factory, d model.Domain, findingType string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		score := model.OutcomeScore{ID: fmt.Sprintf("osc-%d", i), DomainID: d.ID, FindingType: findingType, Kind: model.OutcomeKindForecast, Score: 1, Held: true, Seq: i + 1, CreatedAt: f.Clock.NowISO()}
		if err := f.save("outcome_score", score.ID, score); err != nil {
			t.Fatal(err)
		}
	}
}

func liveCanary(t *testing.T, f *Factory, d model.Domain, findingType string) {
	t.Helper()
	higher := true
	if err := f.save("action", "act-live", model.Action{ID: "act-live", DomainID: d.ID, State: model.ActionConfirmed, HigherIsBetter: &higher}); err != nil {
		t.Fatal(err)
	}
	if err := f.save("canary_action", "act-live", map[string]any{"id": "act-live", "domain_id": d.ID, "action_id": "act-live", "finding_type": findingType, "cost_usd": 0.1, "created_at": f.Clock.NowISO()}); err != nil {
		t.Fatal(err)
	}
}

func scoreCanary(t *testing.T, f *Factory, d model.Domain, findingType string) {
	t.Helper()
	score := model.OutcomeScore{ID: "osc-act", DomainID: d.ID, FindingType: findingType, Kind: model.OutcomeKindAction, ActionID: "act-live", ActionResult: model.ActionImproved, Score: 1, Held: true, Seq: 6}
	if err := f.save("outcome_score", score.ID, score); err != nil {
		t.Fatal(err)
	}
}

func TestPendingPromotionKeepsTheCurrentCaps(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, model.GovernanceHybrid)
	d.OutcomeAutonomy.Enabled = true
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	goodScores(t, f, d, "late", 5)
	got, err := f.lessons().ApplyTrustFromScores(d, "late")
	if err != nil {
		t.Fatal(err)
	}
	if got.PendingLevel != model.TrustLevelLimited || got.Level != model.TrustLevelCanary || got.BlastRadiusCap != 1 || got.CostCapUSD != 1 {
		t.Fatalf("a promotion nobody confirmed changed the caps: %#v", got)
	}
	liveCanary(t, f, d, "late")
	if _, err := f.ConfirmFindingTrust(d.ID, "late", "owner-1"); err == nil {
		t.Fatal("confirmed while the canary has no result yet")
	}
	scoreCanary(t, f, d, "late")
	got, err = f.ConfirmFindingTrust(d.ID, "late", "owner-1")
	if err != nil || got.Level != model.TrustLevelLimited || got.BlastRadiusCap <= 1 {
		t.Fatalf("%#v %v", got, err)
	}
}

func TestHaltedExpansionIsNotPromoted(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, model.GovernanceAutonomous)
	goodScores(t, f, d, "late", 5)
	liveCanary(t, f, d, "late")
	got, err := f.lessons().ApplyTrustFromScores(d, "late")
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExpansionHalted || got.Level != model.TrustLevelCanary || got.BlastRadiusCap != 1 {
		t.Fatalf("%#v", got)
	}
	// Once the action has a result the slot is free and the promotion goes through.
	scoreCanary(t, f, d, "late")
	got, err = f.lessons().ApplyTrustFromScores(d, "late")
	if err != nil || got.ExpansionHalted || got.Level != model.TrustLevelLimited || got.BlastRadiusCap <= 1 {
		t.Fatalf("%#v %v", got, err)
	}
}

func TestPausingHarmfulRulesWaitsForOtherRuleChanges(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, model.GovernanceAutonomous)
	_, lesson := westPattern(t, f, d, map[string]any{"answer": "complete"})
	if err := f.save("action", "act-1", model.Action{ID: "act-1", DomainID: d.ID, LessonIDs: []string{lesson.ID}}); err != nil {
		t.Fatal(err)
	}
	score := model.OutcomeScore{ID: "osc-1", DomainID: d.ID, ActionID: "act-1", ActionResult: model.ActionDegraded}
	f.ruleMu.Lock()
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = f.lessons().PauseHarmfulOutcomeRules(d, score)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("paused a rule while another change held the rules")
	case <-time.After(100 * time.Millisecond):
	}
	if got := lessonState(t, f, lesson.ID); got != model.LessonActive {
		t.Fatalf("lesson is %s", got)
	}
	f.ruleMu.Unlock()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = f.ActivateLesson(lesson.ID, "owner-1", nil)
		}()
	}
	wg.Wait()
	if got := lessonState(t, f, lesson.ID); got != model.LessonPaused {
		t.Fatalf("lesson is %s", got)
	}
}
