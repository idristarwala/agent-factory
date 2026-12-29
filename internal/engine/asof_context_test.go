package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

type gatedForecastProvider struct {
	mu          sync.Mutex
	holdReplay  bool
	entered     chan struct{}
	release     chan struct{}
	proposeSeen []providers.Request
	turnLessons [][]string
}

func (p *gatedForecastProvider) Name() string { return "openai-compatible" }

func (p *gatedForecastProvider) armReplayHold() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holdReplay = true
	p.entered = make(chan struct{}, 8)
	p.release = make(chan struct{})
}

func (p *gatedForecastProvider) waitReplayEntered(t *testing.T, n int, done <-chan error) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-p.entered:
		case err := <-done:
			t.Fatalf("backtest finished before replay hold: %v", err)
		}
	}
}

func (p *gatedForecastProvider) releaseReplay() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.release != nil {
		close(p.release)
		p.release = nil
		p.holdReplay = false
	}
}

func (p *gatedForecastProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	hold := p.holdReplay && req.Purpose == ""
	entered := p.entered
	release := p.release
	if req.Purpose == "propose" {
		p.proposeSeen = append(p.proposeSeen, req)
	}
	if req.Purpose == "turn" {
		p.turnLessons = append(p.turnLessons, append([]string{}, req.Lessons...))
	}
	p.mu.Unlock()
	if hold {
		entered <- struct{}{}
		<-release
	}
	if req.Purpose == "turn" {
		return providers.Response{Text: "live turn ok", Parsed: map[string]any{"answer": "live turn ok"}}, nil
	}
	cited := citedFromSnapshot(req.Snapshot)
	parsed := map[string]any{
		"answer":         map[string]any{"forecast": 100.0, "category": "shoes"},
		"fields":         []any{map[string]any{"name": "forecast", "value": 100.0, "cited_evidence": cited}, map[string]any{"name": "category", "value": "shoes", "cited_evidence": cited}},
		"reasons":        []any{"gated"},
		"doubt":          0.1,
		"cited_evidence": cited,
	}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func citedFromSnapshot(snapshot map[string]any) []any {
	if snapshot == nil {
		return []any{}
	}
	raw, _ := snapshot["facts"].([]any)
	out := make([]any, 0, len(raw))
	for _, item := range raw {
		fact, _ := item.(map[string]any)
		if fact == nil {
			continue
		}
		if id := fmt.Sprint(fact["id"]); id != "" && id != "<nil>" {
			out = append(out, id)
		}
	}
	return out
}

func activateLiveLesson(t *testing.T, f *engine.Factory, domainID, statement string) model.Lesson {
	t.Helper()
	lesson, err := f.CaptureLesson(domainID, statement, "owner", "", map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	lesson.State = model.LessonActive
	lesson.Learned = true
	if err := f.Store.Put("lesson", lesson.ID, lesson); err != nil {
		t.Fatal(err)
	}
	dRaw, err := f.Store.Get("domain", domainID)
	if err != nil || dRaw == nil {
		t.Fatal(err)
	}
	cfg, err := f.Store.Get("configuration", fmt.Sprint(dRaw["current_configuration_id"]))
	if err != nil {
		t.Fatal(err)
	}
	ids := []any{}
	if existing, ok := cfg["active_lesson_ids"].([]any); ok {
		ids = existing
	}
	cfg["active_lesson_ids"] = append(ids, lesson.ID)
	if err := f.Store.Put("configuration", fmt.Sprint(dRaw["current_configuration_id"]), cfg); err != nil {
		t.Fatal(err)
	}
	return lesson
}

func TestLiveTrafficIgnoresConcurrentPointInTimeBacktest(t *testing.T) {
	clk := clock.NewFrozen()
	provider := &gatedForecastProvider{}
	f, err := engine.Open(filepath.Join(t.TempDir(), "asof-live.db"), provider, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	d := defineForecastDomain(t, f, 100)
	hist, _ := settleForecast(t, f, d.ID, "sku-hist", 0)
	asOf := clk.NowISO()
	clk.Advance(2 * time.Hour)

	lesson := activateLiveLesson(t, f, d.ID, "Live lesson created after the historical cutoff")
	mem, _ := f.Sources[d.ID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(d.ID, mem)
	}
	mem.Put("sku-live", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "sku-live", Sensitivity: model.SensitivityInternal})

	auto := false
	liveCase, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "sku-live", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(liveCase.ID, nil); err != nil {
		t.Fatal(err)
	}

	provider.armReplayHold()
	done := make(chan error, 1)
	go func() {
		_, runErr := f.RunPointInTimeBacktest(engine.PointInTimeRequest{DomainID: d.ID, AsOf: asOf, Horizon: "1d", CaseIDs: []string{hist.ID}})
		done <- runErr
	}()
	provider.waitReplayEntered(t, 1, done)

	snap, err := f.Observe(liveCase.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := f.SnapshotFacts(snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) == 0 || facts[0].Status != model.EvidencePresent || fmt.Sprint(facts[0].Value) != "sku-live" {
		t.Fatalf("live Observe during backtest saw historical cutoff: %#v", facts)
	}

	liveRaw, err := f.Store.Get("case", liveCase.ID)
	if err != nil || liveRaw == nil {
		t.Fatal(err)
	}
	liveFacts, err := f.SnapshotFacts(fmt.Sprint(liveRaw["snapshot_id"]))
	if err != nil {
		t.Fatal(err)
	}
	if len(liveFacts) == 0 || liveFacts[0].Status != model.EvidencePresent {
		t.Fatalf("live SnapshotFacts during backtest hid current evidence: %#v", liveFacts)
	}

	prop, err := f.Propose(liveCase.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !lessonIDsContain(prop.LessonIDs, lesson.ID) {
		t.Fatalf("live Propose during backtest hid active lesson %s: %#v", lesson.ID, prop.LessonIDs)
	}
	if len(prop.CitedEvidence) == 0 {
		t.Fatalf("live Propose during backtest dropped current evidence: %#v", prop)
	}

	turn, err := f.RunTurn(liveCase.ID, "what is the live sku?")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Reply == "" {
		t.Fatalf("live RunTurn during backtest returned empty reply: %#v", turn)
	}
	provider.mu.Lock()
	sawLesson := false
	for _, lessons := range provider.turnLessons {
		for _, statement := range lessons {
			if statement == lesson.Statement {
				sawLesson = true
			}
		}
	}
	provider.mu.Unlock()
	if !sawLesson {
		t.Fatal("live RunTurn during backtest hid the active lesson")
	}

	provider.releaseReplay()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentPointInTimeBacktestsKeepSeparateCutoffs(t *testing.T) {
	clk := clock.NewFrozen()
	provider := &gatedForecastProvider{}
	f, err := engine.Open(filepath.Join(t.TempDir(), "asof-two.db"), provider, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	d := defineForecastDomain(t, f, 100)
	c, _ := settleForecast(t, f, d.ID, "sku-two", 0)
	early := clk.NowISO()
	clk.Advance(2 * time.Hour)
	midEvidence := model.Evidence{
		ID: "ev-mid", CaseID: c.ID, Name: "mid_sale", Value: 50, Source: "mid",
		ObservedAt: clk.NowISO(), AvailableAt: clk.NowISO(), EventAt: early,
		Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal, Provenance: "mid",
	}
	if err := f.Store.Put("evidence", midEvidence.ID, midEvidence); err != nil {
		t.Fatal(err)
	}
	snapRaw, _ := f.Store.Get("snapshot", c.SnapshotID)
	if snapRaw != nil {
		ids := []any{}
		if existing, ok := snapRaw["evidence_ids"].([]any); ok {
			ids = existing
		}
		snapRaw["evidence_ids"] = append(ids, midEvidence.ID)
		_ = f.Store.Put("snapshot", c.SnapshotID, snapRaw)
	}
	lateCutoff := clk.NowISO()
	clk.Advance(2 * time.Hour)
	lateEvidence := model.Evidence{
		ID: "ev-late-two", CaseID: c.ID, Name: "late_sale", Value: 75, Source: "late",
		ObservedAt: clk.NowISO(), AvailableAt: clk.NowISO(), EventAt: lateCutoff,
		Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal, Provenance: "late",
	}
	if err := f.Store.Put("evidence", lateEvidence.ID, lateEvidence); err != nil {
		t.Fatal(err)
	}
	if snapRaw != nil {
		snapRaw["evidence_ids"] = append(snapRaw["evidence_ids"].([]any), lateEvidence.ID)
		_ = f.Store.Put("snapshot", c.SnapshotID, snapRaw)
	}

	provider.armReplayHold()
	type outcome struct {
		report model.PointInTimeBacktest
		err    error
	}
	earlyDone := make(chan outcome, 1)
	lateDone := make(chan outcome, 1)
	go func() {
		report, runErr := f.RunPointInTimeBacktest(engine.PointInTimeRequest{DomainID: d.ID, AsOf: early, Horizon: "1d", CaseIDs: []string{c.ID}})
		earlyDone <- outcome{report: report, err: runErr}
	}()
	go func() {
		report, runErr := f.RunPointInTimeBacktest(engine.PointInTimeRequest{DomainID: d.ID, AsOf: lateCutoff, Horizon: "1d", CaseIDs: []string{c.ID}})
		lateDone <- outcome{report: report, err: runErr}
	}()
	failed := make(chan error, 2)
	go func() {
		out := <-earlyDone
		earlyDone <- out
		failed <- out.err
	}()
	go func() {
		out := <-lateDone
		lateDone <- out
		failed <- out.err
	}()
	provider.waitReplayEntered(t, 2, failed)
	provider.releaseReplay()

	earlyOut := <-earlyDone
	lateOut := <-lateDone
	if earlyOut.err != nil {
		t.Fatal(earlyOut.err)
	}
	if lateOut.err != nil {
		t.Fatal(lateOut.err)
	}
	if !leakageHasEvidence(earlyOut.report, midEvidence.ID) || !leakageHasEvidence(earlyOut.report, lateEvidence.ID) {
		t.Fatalf("early backtest missed future evidence: %#v", earlyOut.report.LeakageBlocked)
	}
	if leakageHasEvidence(lateOut.report, midEvidence.ID) {
		t.Fatalf("late backtest inherited the early cutoff: %#v", lateOut.report.LeakageBlocked)
	}
	if !leakageHasEvidence(lateOut.report, lateEvidence.ID) {
		t.Fatalf("late backtest missed its own future evidence: %#v", lateOut.report.LeakageBlocked)
	}
	for _, item := range earlyOut.report.LeakageBlocked {
		if got := fmt.Sprint(item["as_of"]); got != "" && got != early {
			t.Fatalf("early leakage mixed cutoff %s: %#v", got, item)
		}
	}
	for _, item := range lateOut.report.LeakageBlocked {
		if got := fmt.Sprint(item["as_of"]); got != "" && got != lateCutoff {
			t.Fatalf("late leakage mixed cutoff %s: %#v", got, item)
		}
	}
}

func leakageHasEvidence(report model.PointInTimeBacktest, evidenceID string) bool {
	for _, item := range report.LeakageBlocked {
		if fmt.Sprint(item["evidence_id"]) == evidenceID {
			return true
		}
	}
	return false
}

func lessonIDsContain(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
