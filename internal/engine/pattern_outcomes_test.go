package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// liveOutcome admits one case and settles it with a person's answer.
func liveOutcome(t *testing.T, f *Factory, d model.Domain, item, store, answer string) {
	t.Helper()
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: boolPtr(false), Input: map[string]any{"store": store, "period": "p1", "category": "c1"}})
	if err != nil {
		t.Fatal(err)
	}
	dec := model.Decision{ID: "dec-" + item, CaseID: c.ID, Verdict: "correct", ConfirmedAnswer: answer, ActorID: "owner-1", DecidedAt: f.Clock.NowISO()}
	if err := f.save("decision", dec.ID, dec); err != nil {
		t.Fatal(err)
	}
	c.DecisionID = dec.ID
	if err := f.save("case", c.ID, c); err != nil {
		t.Fatal(err)
	}
}

// westPattern stores a validated pattern for store west with an active lesson.
func westPattern(t *testing.T, f *Factory, d model.Domain, effect map[string]any) (PatternValidation, model.Lesson) {
	t.Helper()
	pattern := PatternValidation{
		ID: "pat-west", DomainID: d.ID, Statement: "Parcels for store west are complete", Slice: "west", Verdict: "supports",
		AdjustedP: 0.01, CreatedAt: f.Clock.NowISO(), Match: learning.MatchResult{Verdict: "supports", Effect: 0.8},
	}
	if err := f.save("pattern", pattern.ID, pattern); err != nil {
		t.Fatal(err)
	}
	view, err := f.ReviewPattern(pattern.ID, "owner-1", "approve", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if view.LessonID == "" {
		t.Fatal("the pattern does not show its lesson")
	}
	lesson := switchOnForTest(t, f, d, view.LessonID, effect)
	return pattern, lesson
}

func switchOnForTest(t *testing.T, f *Factory, d model.Domain, id string, effect map[string]any) model.Lesson {
	t.Helper()
	lesson, err := f.getLesson(id)
	if err != nil {
		t.Fatal(err)
	}
	d, err = f.getDomain(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := f.newConfiguration(d, &current, append(append([]string{}, current.ActiveLessonIDs...), id))
	lesson.State, lesson.Learned, lesson.Effect, lesson.ConfigurationID = model.LessonActive, true, effect, cfg.ID
	d.CurrentConfigurationID = cfg.ID
	if err := f.Store.ActivateConfiguration(d, lesson, cfg); err != nil {
		t.Fatal(err)
	}
	return lesson
}

func monitorOnce(t *testing.T, f *Factory) model.PatternMonitorRecord {
	t.Helper()
	got, err := f.MonitorConfirmedPatterns()
	if err != nil || len(got) != 1 {
		t.Fatalf("monitor: %#v %v", got, err)
	}
	return got[0]
}

func lessonState(t *testing.T, f *Factory, id string) model.LessonState {
	t.Helper()
	lesson, err := f.getLesson(id)
	if err != nil {
		t.Fatal(err)
	}
	return lesson.State
}

func TestMonitorFollowsLiveOutcomesInTheSlice(t *testing.T) {
	for _, tc := range []struct {
		name        string
		effect      map[string]any
		west, other string
		want        string
	}{
		{"compared with other stores, reversed", map[string]any{}, "incomplete", "complete", model.PatternExpired},
		{"compared with other stores, holds", map[string]any{}, "complete", "incomplete", model.PatternHealthy},
		{"the lesson's answer, reversed", map[string]any{"answer": "complete"}, "incomplete", "complete", model.PatternExpired},
		{"the lesson's answer, holds", map[string]any{"answer": "complete"}, "complete", "incomplete", model.PatternHealthy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, clk := openWave120W5(t)
			d := defineWave120W5(t, f, "")
			_, lesson := westPattern(t, f, d, tc.effect)
			clk.Advance(time.Second)
			if got := monitorOnce(t, f); got.State != model.PatternInsufficientData {
				t.Fatalf("no outcome says nothing about the pattern, got %s", got.State)
			}
			for i := 0; i < 6; i++ {
				liveOutcome(t, f, d, fmt.Sprintf("west-%d", i), "west", tc.west)
				liveOutcome(t, f, d, fmt.Sprintf("east-%d", i), "east", tc.other)
			}
			first := monitorOnce(t, f)
			if tc.want == model.PatternExpired && first.State != model.PatternWeakening {
				t.Fatalf("first look: %s %#v", first.State, first.History)
			}
			last := monitorOnce(t, f)
			if last.State != tc.want {
				t.Fatalf("state %s, want %s: %#v", last.State, tc.want, last.History)
			}
			want := model.LessonActive
			if tc.want == model.PatternExpired {
				want = model.LessonPaused
			}
			if got := lessonState(t, f, lesson.ID); got != want {
				t.Fatalf("lesson is %s, want %s", got, want)
			}
		})
	}
}

func TestMonitorIgnoresCasesWithoutOutcomes(t *testing.T) {
	f, clk := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	liveOutcome(t, f, d, "before", "west", "incomplete")
	clk.Advance(time.Second)
	westPattern(t, f, d, map[string]any{"answer": "complete"})
	clk.Advance(time.Second)
	for i := 0; i < 6; i++ {
		c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: fmt.Sprintf("open-%d", i), AutoAdvance: boolPtr(false), Input: map[string]any{"store": "west"}, Evidence: []InlineEvidence{
			{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal},
		}})
		if err != nil {
			t.Fatal(err)
		}
		// The factory's own undecided answer is not an outcome.
		if _, err := f.Propose(c.ID, ""); err != nil {
			t.Fatal(err)
		}
		liveOutcome(t, f, d, fmt.Sprintf("elsewhere-%d", i), "east", "incomplete")
	}
	if got := monitorOnce(t, f); got.State != model.PatternInsufficientData || got.History[len(got.History)-1].Support != 0 {
		t.Fatalf("%s %#v", got.State, got.History)
	}
}

func TestFewSupportingOutcomesAreNotWeakening(t *testing.T) {
	if got := agreementStats(3, 3, 0.9, 0.05); got.direction != "holds" || !got.tooFewToTell {
		t.Fatalf("%#v", got)
	}
	if got := agreementStats(6, 12, 0.9, 0.05); got.direction != "weakened" || got.tooFewToTell {
		t.Fatalf("%#v", got)
	}
}

func TestStoppingAValidatedPatternStopsItsLesson(t *testing.T) {
	for action, want := range map[string]model.LessonState{"pause": model.LessonPaused, "withdraw": model.LessonClosed} {
		t.Run(action, func(t *testing.T) {
			f, _ := openWave120W5(t)
			d := defineWave120W5(t, f, "")
			pattern, lesson := westPattern(t, f, d, map[string]any{"answer": "complete"})
			view, err := f.ReviewPattern(pattern.ID, "owner-1", action, "no longer true", "")
			if err != nil {
				t.Fatal(err)
			}
			if view.LessonID != lesson.ID {
				t.Fatalf("lesson %q, want %q", view.LessonID, lesson.ID)
			}
			if got := lessonState(t, f, lesson.ID); got != want {
				t.Fatalf("lesson is %s, want %s", got, want)
			}
			if active := f.activeLessons(); len(active) != 0 {
				t.Fatalf("still active: %#v", active)
			}
		})
	}
}

func TestSliceTextRoundTripsThroughTheApprovalScope(t *testing.T) {
	scope := patternApprovalScope(model.Domain{}, sliceText(map[string]any{"store": "west", "sku": "A"}))
	if scopeAppliesLookup(scope, scopeLookup{Input: map[string]any{"store": "west", "sku": "A"}}) != "applies" {
		t.Fatalf("%#v", scope)
	}
	if scopeAppliesLookup(scope, scopeLookup{Input: map[string]any{"store": "west", "sku": "B"}}) == "applies" {
		t.Fatalf("%#v", scope)
	}
}
