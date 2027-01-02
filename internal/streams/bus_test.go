package streams_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func openBusStore(t *testing.T, name string) (*store.Store, *streams.Bus, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, streams.NewBus(streams.NewLocal(st)), path
}

func TestBusDurableOffsetResumeAfterRestartAndCommitAfterAct(t *testing.T) {
	st, bus, dbPath := openBusStore(t, "bus_resume.db")
	ctx := context.Background()
	sid := streams.CaseStreamID("case-1")

	if _, err := bus.Publish(ctx, sid, streams.AgentMessage{Kind: streams.KindFinding, Key: "f1", Body: "first finding"}); err != nil {
		t.Fatalf("publish 1: %v", err)
	}
	if _, err := bus.Publish(ctx, sid, streams.AgentMessage{Kind: streams.KindHandoff, Body: "handoff to @analyst", Mentions: []string{"analyst"}}); err != nil {
		t.Fatalf("publish 2: %v", err)
	}

	// Handler fails on first attempt -> offset must NOT be committed.
	subCtx, cancel := context.WithCancel(ctx)
	err := bus.SubscribeAgent(subCtx, sid, "analyst:case-1", streams.ReadOptions{}, func(page streams.ConsumerReadResult) error {
		if len(page.Messages) != 2 {
			t.Fatalf("expected 2 unread messages, got %d", len(page.Messages))
		}
		return errors.New("simulated agent failure")
	})
	cancel()
	if err == nil {
		t.Fatalf("expected handler failure to propagate")
	}
	if off, err := st.GetStreamConsumerOffset(sid, "analyst:case-1"); err != nil || off != nil {
		t.Fatalf("expected no committed offset after failed handler, got off=%+v err=%v", off, err)
	}

	// Read and commit after acting.
	page, err := bus.ReadForConsumer(ctx, sid, "analyst:case-1", streams.ReadOptions{})
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("read before commit: len=%d err=%v", len(page.Messages), err)
	}
	if _, err := bus.Commit(sid, "analyst:case-1", page.NextSeq, ""); err != nil {
		t.Fatalf("commit: %v", err)
	}
	_ = st.Close()

	// Re-open database (simulating restart), append message 3, and verify consumer resumes at seq 3 only.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()
	bus2 := streams.NewBus(streams.NewLocal(st2))
	if _, err := bus2.Publish(ctx, sid, streams.AgentMessage{Kind: streams.KindFinding, Key: "f2", Body: "after restart"}); err != nil {
		t.Fatalf("publish 3: %v", err)
	}
	resumed, err := bus2.ReadForConsumer(ctx, sid, "analyst:case-1", streams.ReadOptions{})
	if err != nil {
		t.Fatalf("read after restart: %v", err)
	}
	if len(resumed.Messages) != 1 || resumed.Messages[0].Body != "after restart" {
		t.Fatalf("expected only post-restart message, got %+v", resumed.Messages)
	}
}

func TestBusCheckpointStartContextBudgetAndKeyedCompaction(t *testing.T) {
	_, bus, _ := openBusStore(t, "bus_checkpoint.db")
	ctx := context.Background()
	sid := streams.CaseStreamID("case-cp")

	// Publish findings, hypotheses, lessons, decisions, verdicts, and open questions.
	msgs := []streams.AgentMessage{
		{Kind: streams.KindFinding, Key: "f1", Status: "open", Body: "v1 finding", EvidenceRefs: []string{"ev-1"}},
		{Kind: streams.KindFinding, Key: "f1", Status: "open", Body: "v2 finding updated", EvidenceRefs: []string{"ev-2"}},
		{Kind: streams.KindHypothesis, Key: "h1", Status: "proposed", Body: "hyp v1"},
		{Kind: streams.KindHypothesis, Key: "h1", Status: "confirmed", Body: "hyp confirmed"},
		{Kind: streams.KindLesson, Key: "l1", Status: "draft", Body: "lesson v1"},
		{Kind: streams.KindLesson, Key: "l1", Status: "active", Body: "lesson active"},
		{Kind: streams.KindDecision, Body: "decision 1: accept"},
		{Kind: streams.KindVerdict, Body: "verdict 1: confirmed"},
		{Kind: streams.KindQuestion, Body: "why did store 4 spike?"},
	}
	for _, m := range msgs {
		if _, err := bus.Publish(ctx, sid, m); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}

	// Verify keyed compaction keeps latest per key and never drops decisions/verdicts.
	compactedPage, err := bus.ReadForConsumer(ctx, sid, "compact-reader", streams.ReadOptions{CompactKeyed: true})
	if err != nil {
		t.Fatalf("read compacted: %v", err)
	}
	if len(compactedPage.Messages) != 6 {
		t.Fatalf("expected 6 compacted messages (f1v2, h1v2, l1v2, decision, verdict, question), got %d: %+v", len(compactedPage.Messages), compactedPage.Messages)
	}

	// Append deterministic checkpoint with labelled model summary.
	_, cp, err := bus.CompactCheckpoint(ctx, sid, "optional model narrative")
	if err != nil {
		t.Fatalf("CompactCheckpoint: %v", err)
	}
	if cp.OpenFindings["f1"].Body != "v2 finding updated" {
		t.Fatalf("expected latest finding in checkpoint, got %+v", cp.OpenFindings)
	}
	if cp.Hypotheses["h1"].Status != "confirmed" {
		t.Fatalf("expected confirmed hypothesis in checkpoint, got %+v", cp.Hypotheses)
	}
	if len(cp.Decisions) != 1 || len(cp.Verdicts) != 1 || len(cp.OpenQuestions) != 1 {
		t.Fatalf("expected decisions, verdicts, and questions preserved in checkpoint: %+v", cp)
	}
	if len(cp.EvidenceRefs) != 2 || cp.EvidenceRefs[0].Offset == "" {
		t.Fatalf("expected evidence refs with source offsets, got %+v", cp.EvidenceRefs)
	}
	if cp.ModelSummaryLabel != streams.ModelSummaryLabel || cp.ModelSummary != "optional model narrative" {
		t.Fatalf("expected labelled model summary, got label=%q summary=%q", cp.ModelSummaryLabel, cp.ModelSummary)
	}

	// Append 3 new tail messages after checkpoint.
	for _, body := range []string{"tail-1 payload " + string(make([]byte, 80)), "tail-2 payload " + string(make([]byte, 80)), "tail-3 newest"} {
		if _, err := bus.Publish(ctx, sid, streams.AgentMessage{Kind: streams.KindBoard, Body: body}); err != nil {
			t.Fatalf("publish tail: %v", err)
		}
	}

	// First read for a new consumer starts from latest checkpoint (not -1), so it gets Checkpoint + 3 tail messages.
	fresh, err := bus.ReadForConsumer(ctx, sid, "new-agent", streams.ReadOptions{})
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if fresh.Checkpoint == nil || len(fresh.Messages) != 3 {
		t.Fatalf("expected first read to start from checkpoint with 3 tail messages, got cp=%v msgs=%d", fresh.Checkpoint != nil, len(fresh.Messages))
	}

	// Context budget smaller than full tail returns Checkpoint + newest tail and sets BudgetTrimmed=true.
	budgeted, err := bus.ReadForConsumer(ctx, sid, "budget-agent", streams.ReadOptions{ContextBudgetBytes: 220})
	if err != nil {
		t.Fatalf("budgeted read: %v", err)
	}
	if !budgeted.BudgetTrimmed || budgeted.Checkpoint == nil || len(budgeted.Messages) >= 3 || budgeted.Messages[len(budgeted.Messages)-1].Body != "tail-3 newest" {
		t.Fatalf("expected budget-trimmed newest tail with checkpoint, got trimmed=%v len=%d msgs=%+v", budgeted.BudgetTrimmed, len(budgeted.Messages), budgeted.Messages)
	}

	// Resetting a committed consumer makes its next read start from the latest checkpoint again.
	if _, err := bus.Commit(sid, "new-agent", fresh.NextSeq, ""); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := bus.Reset(sid, "new-agent"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	afterReset, err := bus.ReadForConsumer(ctx, sid, "new-agent", streams.ReadOptions{})
	if err != nil || afterReset.Checkpoint == nil || len(afterReset.Messages) != 3 {
		t.Fatalf("expected reset read to restart from latest checkpoint, got cp=%v msgs=%d err=%v", afterReset.Checkpoint != nil, len(afterReset.Messages), err)
	}
}

func TestBusWatermarkRetentionTruncationAndAsOfReads(t *testing.T) {
	st, bus, _ := openBusStore(t, "bus_watermark.db")
	ctx := context.Background()
	sid := streams.DomainStreamID("dom-retail")

	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		ts := clock.Format(baseTime.Add(time.Duration(i) * time.Hour))
		if _, err := bus.Publish(ctx, sid, streams.AgentMessage{
			Kind:      streams.KindFinding,
			Key:       "f",
			Body:      "msg",
			CreatedAt: ts,
		}); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}

	// As-of read at baseTime+1h must only see the first 2 messages (seq 1 and 2), never future ones.
	asOf := clock.Format(baseTime.Add(1 * time.Hour))
	backtest, err := bus.ReadForConsumer(ctx, sid, "backtest-agent", streams.ReadOptions{AsOf: asOf})
	if err != nil {
		t.Fatalf("as-of read: %v", err)
	}
	if len(backtest.Messages) != 2 {
		t.Fatalf("expected 2 messages <= asOf, got %d", len(backtest.Messages))
	}

	// Active consumer committed at seq 2 protects seq 3 and 4 from retention even when expired.
	if _, err := bus.Commit(sid, "active-agent", 2, clock.Format(baseTime.Add(2*time.Hour))); err != nil {
		t.Fatalf("commit active-agent: %v", err)
	}
	// Add a checkpoint at seq 5 (also old) so seq 5 is protected as the latest checkpoint.
	if _, _, err := bus.CompactCheckpoint(ctx, sid, ""); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}

	now := baseTime.Add(72 * time.Hour)
	res, err := st.Retain(store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}, now)
	if err != nil {
		t.Fatalf("retain: %v", err)
	}
	var pruned int
	for _, r := range res {
		if r.Kind == "stream_messages" {
			pruned = r.Rows
		}
	}
	// Only seq 1 and 2 (<= minActiveConsumerSeq 2 and < checkpoint 5) should be deleted; seq 3, 4, 5 stay.
	if pruned != 2 {
		t.Fatalf("expected watermark retention to delete exactly 2 rows (seq 1..2), deleted %d", pruned)
	}
	earliest, ok, err := st.EarliestStreamSeq(sid)
	if err != nil || !ok || earliest != 3 {
		t.Fatalf("expected earliest retained seq 3, got %d (ok=%v err=%v)", earliest, ok, err)
	}

	// A lagging consumer whose committed offset was seq 1 now gets an explicit Truncated response pointing to checkpoint.
	if _, err := bus.Commit(sid, "lagging-agent", 1, clock.Format(baseTime)); err != nil {
		t.Fatalf("commit lagging: %v", err)
	}
	lagRead, err := bus.ReadForConsumer(ctx, sid, "lagging-agent", streams.ReadOptions{})
	if err != nil {
		t.Fatalf("lagging read: %v", err)
	}
	if !lagRead.Truncated || lagRead.Checkpoint == nil || lagRead.CheckpointOffset == "" || lagRead.EarliestOffset == "" {
		t.Fatalf("expected explicit Truncated=true pointing to checkpoint, got %+v", lagRead)
	}
}

func TestBusCrossDomainPubSubSealedRefusalAndTenantIsolation(t *testing.T) {
	st, bus, _ := openBusStore(t, "bus_tenant.db")
	ctxA := store.WithTenant(context.Background(), "tenant-a")
	ctxB := store.WithTenant(context.Background(), "tenant-b")
	busA := bus.For(ctxA)
	busB := bus.For(ctxB)
	_ = st

	topic := streams.CrossDomainStreamID("retail.patterns.validated")

	// Cross-domain publish with sealed label/holdout key must be refused.
	if _, err := busA.Publish(ctxA, topic, streams.AgentMessage{
		Kind:    streams.KindPatternShared,
		Payload: map[string]any{"pattern_id": "p1", "ground_truth": "leak"},
	}); err == nil {
		t.Fatalf("expected cross-domain publish with ground_truth to be refused")
	}

	// Clean pattern published by discovery domain in tenant A reaches forecasting consumer in tenant A.
	if _, err := busA.Publish(ctxA, topic, streams.AgentMessage{
		Kind:     streams.KindPatternShared,
		DomainID: "retail-discovery",
		Key:      "pat-42",
		Body:     "holiday stockout lift confirmed",
		Payload:  map[string]any{"pattern_id": "pat-42", "slice": "region=west"},
	}); err != nil {
		t.Fatalf("publish tenant A: %v", err)
	}

	gotA, err := busA.ReadForConsumer(ctxA, topic, "forecasting:dom-forecast", streams.ReadOptions{})
	if err != nil || len(gotA.Messages) != 1 || gotA.Messages[0].Key != "pat-42" {
		t.Fatalf("expected tenant A forecasting consumer to receive pat-42, got %+v err=%v", gotA, err)
	}

	// Tenant B must NOT see tenant A's cross-domain stream.
	if _, err := busB.ReadForConsumer(ctxB, topic, "forecasting:dom-forecast", streams.ReadOptions{}); err == nil {
		t.Fatalf("expected tenant B not to see tenant A's cross-domain stream")
	}
}
