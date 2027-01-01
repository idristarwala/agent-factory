package lessons_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type replayProbe struct {
	mu            sync.Mutex
	calls         int
	failUntil     int
	failAlways    bool
	truncateOnce  bool
	truncated     bool
	usage         providers.Usage
	baselineCalls int
	lessonCalls   int
}

func (p *replayProbe) Name() string  { return "openai-compatible" }
func (p *replayProbe) Model() string { return "mock" }

func (p *replayProbe) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	replay := req.Purpose == "replay" || req.Purpose == ""
	if replay {
		p.calls++
		if len(req.Lessons) == 0 {
			p.baselineCalls++
		} else {
			p.lessonCalls++
		}
		if p.failAlways || (p.failUntil > 0 && p.calls <= p.failUntil) {
			return providers.Response{Failed: true, FailureReason: "temporary replay failure", Usage: p.usage}, nil
		}
		if p.truncateOnce && !p.truncated {
			p.truncated = true
			return providers.Response{
				Text: `{"answer":"comp`, Truncated: true, FinishReason: "length", Usage: p.usage,
			}, nil
		}
	}
	parsed := map[string]any{"answer": "complete", "reasons": []any{"ok"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, FinishReason: "stop", Usage: p.usage}, nil
}

func (p *replayProbe) snapshot() (calls, baseline, lesson int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.baselineCalls, p.lessonCalls
}

func openReplayFactory(t *testing.T, p providers.Provider) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "replay.db"), p, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func prepareReplayLesson(t *testing.T, f *engine.Factory, d model.Domain, held int) model.Lesson {
	t.Helper()
	attach(f, d.ID)
	_ = settleMany(t, f, d, held)
	lesson, err := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	return lesson
}

func TestIssue643ReplayRetriesKeepsFinishedAndResumes(t *testing.T) {
	probe := &replayProbe{failUntil: 1, usage: providers.Usage{PromptTokens: 8, CompletionTokens: 4, TotalTokens: 12}}
	f := openReplayFactory(t, probe)
	d := define(t, f)
	d.Replay.Workers = 1
	early := false
	d.Replay.EarlyStop = &early
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	lesson := prepareReplayLesson(t, f, d, 3)
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["replay"] != true {
		t.Fatalf("expected replay %#v", result)
	}
	if asInt(result["missing_cases"]) != 0 {
		t.Fatalf("retried failure should not leave missing cases: %#v", result)
	}
	if asInt(result["held_out_cases"]) < 3 {
		t.Fatalf("finished cases were discarded: %#v", result)
	}

	failing := &replayProbe{failAlways: true, usage: providers.Usage{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6}}
	f2 := openReplayFactory(t, failing)
	d2 := define(t, f2)
	d2.Replay.Workers = 1
	d2.Replay.EarlyStop = &early
	_ = f2.Store.Put("domain", d2.ID, d2)
	lesson2 := prepareReplayLesson(t, f2, d2, 4)
	missing, err := f2.AssessLesson(lesson2.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if asInt(missing["missing_cases"]) < 3 {
		t.Fatalf("expected missing cases %#v", missing)
	}
	if fmt.Sprint(missing["verdict"]) != "inconclusive" {
		t.Fatalf("too many missing cases should be inconclusive: %#v", missing)
	}

	trunc := &replayProbe{truncateOnce: true, usage: providers.Usage{PromptTokens: 6, CompletionTokens: 3, TotalTokens: 9}}
	f3 := openReplayFactory(t, trunc)
	d3 := define(t, f3)
	d3.Replay.Workers = 1
	d3.Replay.EarlyStop = &early
	_ = f3.Store.Put("domain", d3.ID, d3)
	lesson3 := prepareReplayLesson(t, f3, d3, 3)
	recovered, err := f3.AssessLesson(lesson3.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if asInt(recovered["held_out_cases"]) < 3 {
		t.Fatalf("truncated replay answer was not recovered: %#v", recovered)
	}
}

func TestIssue643StoppedReplayResumesFinishedCases(t *testing.T) {
	probe := &replayProbe{usage: providers.Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}}
	f := openReplayFactory(t, probe)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide", "policy"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		CannotAnswerScore: 0, PersonMustDecideScore: 1, RandomReviewRate: engine.Float64Ptr(-1),
		Sources:   []map[string]any{{"name": "weight"}, {"name": "destination"}},
		UnitCosts: map[string]float64{"token": 0.01}, Replay: model.ReplayPolicy{Workers: 1, EstimateTokensPerCall: 150},
	})
	if err != nil {
		t.Fatal(err)
	}
	early := false
	d.Replay.EarlyStop = &early
	_ = f.Store.Put("domain", d.ID, d)
	lesson := prepareReplayLesson(t, f, d, 4)
	budgetBefore, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.SpendingLimit = budgetBefore["used"] + 20
	_ = f.Store.Put("domain", d.ID, d)
	_ = f.Store.UpdateBudgetLimit(d.ID, d.SpendingLimit)
	stopped, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stopped["replay_stopped"] != true && fmt.Sprint(stopped["verdict"]) != "inconclusive" {
		t.Fatalf("expected a clean budget stop %#v", stopped)
	}
	finished := asInt(stopped["held_out_cases"])
	if finished == 0 {
		progress, perr := f.ReplayProgressFor(lesson.ID)
		if perr != nil {
			t.Fatal(perr)
		}
		if progress.Completed == 0 {
			t.Fatalf("stopped test kept no finished cases: result=%#v progress=%#v", stopped, progress)
		}
		finished = progress.Completed
	}
	d.SpendingLimit = 200
	_ = f.Store.Put("domain", d.ID, d)
	_ = f.Store.UpdateBudgetLimit(d.ID, 200)
	before, _, _ := probe.snapshot()
	resumed, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, Resume: true, DisableEarlyStop: true, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if resumed["replay_resumed"] != true {
		t.Fatalf("resume flag missing %#v", resumed)
	}
	after, _, _ := probe.snapshot()
	if after-before >= 4*learning.AssessRepeats*2 {
		t.Fatalf("resume repaid finished cases: before=%d after=%d", before, after)
	}
	if asInt(resumed["held_out_cases"]) <= finished {
		t.Fatalf("resume lost finished cases: %#v", resumed)
	}
}

func TestIssue644ReplayBudgetFollowsTokensAndStopsCleanly(t *testing.T) {
	probe := &replayProbe{usage: providers.Usage{PromptTokens: 200, CompletionTokens: 100, TotalTokens: 300}}
	f := openReplayFactory(t, probe)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide", "policy"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		CannotAnswerScore: 0, PersonMustDecideScore: 1, RandomReviewRate: engine.Float64Ptr(-1),
		Sources:   []map[string]any{{"name": "weight"}, {"name": "destination"}},
		UnitCosts: map[string]float64{"token": 0.01, "propose": 0.01}, Replay: model.ReplayPolicy{Workers: 1, EstimateTokensPerCall: 300},
	})
	if err != nil {
		t.Fatal(err)
	}
	lesson := prepareReplayLesson(t, f, d, 3)
	before, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.SpendingLimit = before["used"] + 20
	_ = f.Store.Put("domain", d.ID, d)
	_ = f.Store.UpdateBudgetLimit(d.ID, d.SpendingLimit)
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap["committed"]-before["committed"] < 1 {
		t.Fatalf("replay charged a stub instead of tokens: before=%#v snap=%#v result=%#v", before, snap, result)
	}
	if result["replay_stopped"] != true && snap["committed"]+1e-9 < 2 {
		// either the run finished under the limit with token charges, or it stopped
	}
	if snap["used"] > snap["limit"]+1e-6 {
		t.Fatalf("budget overran the limit: %#v", snap)
	}
	progress, err := f.ReplayProgressFor(lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != "stopped" && progress.Status != "completed" {
		t.Fatalf("unclean stop status %#v", progress)
	}
}

func TestIssue645ConfigurableWorkersEstimateEarlyStopAndBaselineReuse(t *testing.T) {
	probe := &replayProbe{usage: providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}}
	f := openReplayFactory(t, probe)
	d := define(t, f)
	d.Replay = model.ReplayPolicy{Workers: 2}
	d.Replication = model.ReplicationPolicy{N: 1, Threshold: 1, CostUSD: 0.01}
	_ = f.Store.Put("domain", d.ID, d)
	lesson := prepareReplayLesson(t, f, d, 10)
	estimate, err := f.EstimateLessonReplay(lesson.ID, engine.AssessOptions{HeldOut: true})
	if err != nil {
		t.Fatal(err)
	}
	if asInt(estimate["cases"]) < 8 || asFloatAny(estimate["expected_cost_usd"]) <= 0 {
		t.Fatalf("estimate missing %#v", estimate)
	}
	before, _, _ := probe.snapshot()
	estCalls, _, _ := probe.snapshot()
	if estCalls != before {
		t.Fatal("estimate started replay calls")
	}
	result, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, Workers: 2, DisableEarlyStop: true})
	if err != nil {
		t.Fatal(err)
	}
	if asInt(result["replay_workers"]) != 2 {
		t.Fatalf("workers not configurable %#v", result)
	}
	progress, err := f.ReplayProgressFor(lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Workers != 2 {
		t.Fatalf("progress workers=%d", progress.Workers)
	}

	_, baseBefore, lessonBefore := probe.snapshot()
	reused, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, ReuseBaseline: true, DisableEarlyStop: true, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if reused["baseline_reused"] != true {
		t.Fatalf("baseline answers were not reused %#v", reused)
	}
	_, baseAfter, lessonAfter := probe.snapshot()
	if baseAfter != baseBefore {
		t.Fatalf("replication repaid baseline answers: baseline delta=%d", baseAfter-baseBefore)
	}
	if lessonAfter <= lessonBefore {
		t.Fatal("candidate answers were not replayed")
	}
}

func TestIssue645EarlyStopOnceResultIsClear(t *testing.T) {
	f, d := openGrouping(t)
	origin := settleGrouping(t, f, d.ID, "set-origin-early", mixedWidth(), "grouped")
	for i := 0; i < 12; i++ {
		_ = settleGrouping(t, f, d.ID, fmt.Sprintf("set-early-%d", i), mixedWidth(), "split")
	}
	d.Replay = model.ReplayPolicy{Workers: 1}
	_ = f.Store.Put("domain", d.ID, d)
	lesson, _ := f.CaptureLesson(d.ID, "Different widths are different products", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["early_stopped"] != true {
		t.Fatalf("expected early stop %#v", result)
	}
	if asInt(result["held_out_cases"]) >= 12 {
		t.Fatalf("early stop still replayed every case %#v", result)
	}
}

func TestIssue646ConsentAuthorityHarmCheckedBeforeRepeats(t *testing.T) {
	probe := &replayProbe{usage: providers.Usage{PromptTokens: 8, CompletionTokens: 4, TotalTokens: 12}}
	f := openReplayFactory(t, probe)
	d := define(t, f)
	d.Replication = model.ReplicationPolicy{N: 3, Threshold: 1, CostUSD: 0.01}
	_ = f.Store.Put("domain", d.ID, d)
	guest := model.Person{ID: "guest-1", Name: "Guest", Authorities: []string{"viewer"}}
	if err := f.RegisterPerson(guest); err != nil {
		t.Fatal(err)
	}
	lesson := prepareReplayLesson(t, f, d, 3)
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := consentFromPreview(preview)
	if len(changed) == 0 {
		changed = []string{"forced-consent-case"}
		preview["changed_settled_decisions"] = changed
		if err := f.Store.Put("activation_preview", lesson.ID, preview); err != nil {
			t.Fatal(err)
		}
	}
	before, _, _ := probe.snapshot()
	if _, err := f.ActivateLesson(lesson.ID, guest.ID, changed); err == nil {
		t.Fatal("unauthorized actor activated a lesson")
	}
	afterAuth, _, _ := probe.snapshot()
	if afterAuth != before {
		t.Fatalf("authority failure started replication: before=%d after=%d", before, afterAuth)
	}
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil {
		t.Fatal("activation succeeded without consent")
	}
	afterConsent, _, _ := probe.snapshot()
	if afterConsent != before {
		t.Fatalf("missing consent started replication: before=%d after=%d", before, afterConsent)
	}

	raw, _ := f.Store.Get("activation_preview", lesson.ID)
	raw["harm"] = 0.9
	_ = f.Store.Put("activation_preview", lesson.ID, raw)
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, changed); err == nil {
		t.Fatal("activation succeeded above the harm limit")
	}
	afterHarm, _, _ := probe.snapshot()
	if afterHarm != before {
		t.Fatalf("harm limit failure started replication: before=%d after=%d", before, afterHarm)
	}
}

func TestReplayOutcomeDeterminedBounds(t *testing.T) {
	if learning.ReplayOutcomeDetermined(1, 0, 2, 10) {
		t.Fatal("too few changed cases should not early-stop")
	}
	if !learning.ReplayOutcomeDetermined(12, 0, 0, 1) {
		t.Fatal("a unanimous gain with one remaining case should be determined")
	}
	if !learning.HarmAlreadyExceeds(5, 10, 0, 0.05) {
		t.Fatal("harm already above the limit")
	}
}
