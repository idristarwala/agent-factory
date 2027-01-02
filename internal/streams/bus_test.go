package streams_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

var busStart = time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

func openBus(t *testing.T) (*store.Store, *streams.Bus, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, streams.NewBus(streams.NewLocal(st)), path
}

func publish(t *testing.T, bus *streams.Bus, sid string, msgs ...streams.AgentMessage) {
	t.Helper()
	for _, msg := range msgs {
		if _, err := bus.Publish(context.Background(), sid, msg); err != nil {
			t.Fatal(err)
		}
	}
}

func read(t *testing.T, bus *streams.Bus, sid, consumer string, opts streams.ReadOptions) streams.ConsumerReadResult {
	t.Helper()
	got, err := bus.ReadForConsumer(context.Background(), sid, consumer, opts)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func compact(t *testing.T, bus *streams.Bus, sid string) *streams.StreamCheckpoint {
	t.Helper()
	cp, err := bus.CompactCheckpoint(context.Background(), sid, "")
	if err != nil {
		t.Fatal(err)
	}
	return cp
}

func bodies(msgs []streams.AgentMessage) string {
	var out []string
	for _, msg := range msgs {
		out = append(out, msg.Body)
	}
	return strings.Join(out, ",")
}

func entryBodies(entries []streams.CheckpointEntry) string {
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Body)
	}
	return strings.Join(out, ",")
}

func finding(n int) streams.AgentMessage {
	return streams.AgentMessage{Kind: streams.KindFinding, Key: fmt.Sprintf("f%d", n), Body: fmt.Sprintf("m%d", n)}
}

func TestBusResumesAfterRestartAndCommitsOnlyAfterTheHandler(t *testing.T) {
	st, bus, path := openBus(t)
	sid := streams.CaseStreamID("case-1")
	publish(t, bus, sid, finding(1), finding(2))
	failed := errors.New("the agent failed")
	err := bus.Drain(context.Background(), sid, "analyst", streams.ReadOptions{}, func(streams.ConsumerReadResult) error { return failed })
	if !errors.Is(err, failed) {
		t.Fatalf("drain error = %v", err)
	}
	if off, err := st.GetStreamConsumerOffset(sid, "analyst"); err != nil || off != nil {
		t.Fatalf("a failed handler committed %+v, %v", off, err)
	}
	if got := read(t, bus, sid, "analyst", streams.ReadOptions{}); bodies(got.Messages) != "m1,m2" {
		t.Fatalf("messages after a failed handler = %s", bodies(got.Messages))
	}
	if _, err := bus.Commit(sid, "analyst", 2, ""); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	again, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	bus = streams.NewBus(streams.NewLocal(again))
	publish(t, bus, sid, finding(3))
	if got := read(t, bus, sid, "analyst", streams.ReadOptions{}); bodies(got.Messages) != "m3" || got.CommittedSeq != 2 {
		t.Fatalf("after restart = %s from %d", bodies(got.Messages), got.CommittedSeq)
	}
	// A replay returns the state again and says where the new part starts.
	if got := read(t, bus, sid, "analyst", streams.ReadOptions{Replay: true}); bodies(got.Messages) != "m1,m2,m3" || got.CommittedSeq != 2 {
		t.Fatalf("replay = %s from %d", bodies(got.Messages), got.CommittedSeq)
	}
}

func TestBusDrainReadsEveryPage(t *testing.T) {
	_, bus, _ := openBus(t)
	sid := streams.CaseStreamID("pages")
	for i := 1; i <= 7; i++ {
		publish(t, bus, sid, finding(i))
	}
	// Engine events share the stream. They are not agent messages, but the offset passes them.
	if _, err := bus.Local.Append(context.Background(), sid, []byte(`{"kind":"case_board","seq":1}`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	drain := func() {
		if err := bus.Drain(context.Background(), sid, "slow", streams.ReadOptions{Limit: 3}, func(page streams.ConsumerReadResult) error {
			seen = append(seen, bodies(page.Messages))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	drain()
	drain()
	if got := strings.Join(seen, "|"); got != "m1,m2,m3|m4,m5,m6|m7" {
		t.Fatalf("pages = %s", got)
	}
	if got := read(t, bus, sid, "slow", streams.ReadOptions{}); got.CommittedSeq != 8 || !got.UpToDate {
		t.Fatalf("offset = %d", got.CommittedSeq)
	}
}

func TestBusCheckpointKeepsStateAndClosesWhatWasAnswered(t *testing.T) {
	st, bus, _ := openBus(t)
	busCheckpointKeepsStateAndClosesWhatWasAnswered(t, st, bus)
}

func busCheckpointKeepsStateAndClosesWhatWasAnswered(t *testing.T, _ *store.Store, bus *streams.Bus) {
	sid := streams.CaseStreamID("state")
	publish(t, bus, sid,
		streams.AgentMessage{Kind: streams.KindFinding, Key: "f1", Body: "old", EvidenceRefs: []string{"ev-1"}},
		streams.AgentMessage{Kind: streams.KindFinding, Key: "f1", Body: "new", EvidenceRefs: []string{"ev-2"}},
		streams.AgentMessage{Kind: streams.KindFinding, Key: "f2", Body: "gone"},
		streams.AgentMessage{Kind: streams.KindFinding, Key: "f2", Status: "withdrawn"},
		streams.AgentMessage{Kind: streams.KindHypothesis, Key: "h1", Status: "proposed", Body: "guess"},
		streams.AgentMessage{Kind: streams.KindHypothesis, Key: "h1", Status: "refuted", Body: "tested"},
		streams.AgentMessage{Kind: streams.KindLesson, Key: "l1", Body: "lesson"},
		streams.AgentMessage{Kind: streams.KindPatternShared, Key: "p1", Body: "pattern"},
		streams.AgentMessage{Kind: streams.KindQuestion, AuthorID: "a", Mentions: []string{"b"}, Body: "answered by b"},
		streams.AgentMessage{Kind: streams.KindQuestion, AuthorID: "a", Mentions: []string{"c"}, Body: "still open"},
		streams.AgentMessage{Kind: streams.KindQuestion, Key: "q", AuthorID: "x", Body: "answered by key"},
		streams.AgentMessage{Kind: streams.KindFinding, Key: streams.FindingKeyPrefix + "b", AuthorID: "b", Body: "b's first report"},
		streams.AgentMessage{Kind: streams.KindReply, Key: streams.FindingKeyPrefix + "b", AuthorID: "b", Mentions: []string{"a"}, Body: "b's new report"},
		streams.AgentMessage{Kind: streams.KindReply, Key: "q", AuthorID: "y", Body: "reply"},
		streams.AgentMessage{Kind: streams.KindChallenge, Body: "challenge 1"},
		streams.AgentMessage{Kind: streams.KindRevision, Body: "revised"},
		streams.AgentMessage{Kind: streams.KindChallenge, Body: "challenge 2"},
		streams.AgentMessage{Kind: streams.KindSteer, Body: "look west"},
		streams.AgentMessage{Kind: streams.KindDecision, Body: "accept"},
	)
	if _, err := bus.Local.Append(context.Background(), sid, []byte(`{"kind":"decide","decision_id":"d-1","verdict":"edit","confirmed_answer":{"n":4}}`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	cp, err := bus.CompactCheckpoint(context.Background(), sid, "a model wrote this")
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string][2]string{
		"findings":     {entryBodies(cp.OpenFindings), "new,b's new report,reply,revised"},
		"hypotheses":   {entryBodies(cp.Hypotheses), "tested"},
		"lessons":      {entryBodies(cp.Lessons), "lesson"},
		"patterns":     {entryBodies(cp.Patterns), "pattern"},
		"questions":    {entryBodies(cp.OpenQuestions), "still open"},
		"challenges":   {entryBodies(cp.OpenChallenges), "challenge 2"},
		"instructions": {entryBodies(cp.Instructions), "look west"},
		"decisions":    {entryBodies(cp.Decisions), `accept,decided edit {"n":4}`},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
		}
	}
	if cp.OpenFindings[0].EvidenceRefs[0] != "ev-2" || cp.OpenFindings[0].Offset == "" {
		t.Errorf("finding lost its source: %+v", cp.OpenFindings[0])
	}
	if cp.ModelSummary != "a model wrote this" || cp.ModelSummaryLabel != streams.ModelSummaryLabel {
		t.Errorf("summary = %q labelled %q", cp.ModelSummary, cp.ModelSummaryLabel)
	}
	publish(t, bus, sid, streams.AgentMessage{Kind: streams.KindVerdict, Body: "done"})
	next := compact(t, bus, sid)
	if next.PrevSeq != cp.Seq || next.ModelSummary != "" || len(next.OpenChallenges) != 0 || entryBodies(next.Verdicts) != "done" || len(next.Decisions) != 2 {
		t.Errorf("second checkpoint = %+v", next)
	}
	if entries := next.Entries(); entries[0].Body != "new" || entries[len(entries)-1].Body != "done" {
		t.Errorf("entries are not in stream order: %s", entryBodies(entries))
	}
}

func TestBusFirstReadKeepsMessagesWrittenDuringCompaction(t *testing.T) {
	st, bus, _ := openBus(t)
	busFirstReadKeepsMessagesWrittenDuringCompaction(t, st, bus)
}

func busFirstReadKeepsMessagesWrittenDuringCompaction(t *testing.T, st *store.Store, bus *streams.Bus) {
	sid := streams.CaseStreamID("race")
	publish(t, bus, sid, finding(1), finding(2), finding(3))
	// A checkpoint that read only the first two messages, as when m3 arrived meanwhile.
	raw, _ := json.Marshal(map[string]any{"envelope": 1, "kind": "checkpoint", "checkpoint": map[string]any{"through_seq": 2, "through_offset": store.FormatStreamOffset(2)}})
	if _, err := st.AppendStreamCheckpoint(sid, 0, 2, raw, nil, clock.Format(busStart)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, bus, sid, "new", streams.ReadOptions{}); got.Checkpoint == nil || bodies(got.Messages) != "m3" {
		t.Fatalf("first read = %s", bodies(got.Messages))
	}
	if cp := compact(t, bus, sid); entryBodies(cp.OpenFindings) != "m3" {
		t.Fatalf("next checkpoint = %s", entryBodies(cp.OpenFindings))
	}
	if _, err := st.AppendStreamCheckpoint(sid, 0, 2, raw, nil, clock.Format(busStart)); !errors.Is(err, store.ErrCheckpointMoved) {
		t.Fatalf("a stale compactor got %v", err)
	}
}

func TestBusConcurrentWritersAndCompactorsLoseNothing(t *testing.T) {
	st, bus, _ := openBus(t)
	busConcurrentWritersAndCompactorsLoseNothing(t, st, bus)
}

func busConcurrentWritersAndCompactorsLoseNothing(t *testing.T, _ *store.Store, bus *streams.Bus) {
	sid := streams.CaseStreamID("busy")
	publish(t, bus, sid, streams.AgentMessage{Kind: streams.KindDecision, Body: "first"})
	var wg sync.WaitGroup
	fail := make(chan error, 80)
	for w := 0; w < 3; w++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				if _, err := bus.Publish(context.Background(), sid, streams.AgentMessage{Kind: streams.KindDecision, Body: "d"}); err != nil {
					fail <- err
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 3; i++ {
				if _, err := bus.CompactCheckpoint(context.Background(), sid, ""); err != nil && !errors.Is(err, store.ErrCheckpointMoved) {
					fail <- err
				}
			}
		}()
	}
	wg.Wait()
	close(fail)
	for err := range fail {
		t.Error(err)
	}
	if cp := compact(t, bus, sid); len(cp.Decisions) != 46 {
		t.Fatalf("decisions = %d, want 46", len(cp.Decisions))
	}
}

func TestBusCheckpointCoversLongStreamsAndArchivesOldDecisions(t *testing.T) {
	st, bus, _ := openBus(t)
	sid := streams.DomainStreamID("long")
	const total = 10_050
	if _, err := bus.Local.Ensure(context.Background(), sid, ""); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= total; i++ {
		if _, err := tx.Exec(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, '')`,
			sid, i, store.FormatStreamOffset(int64(i)), fmt.Sprintf(`{"envelope":1,"kind":"decision","body":"d%d"}`, i), clock.Format(busStart)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`UPDATE durable_streams SET next_seq = ? WHERE id = ?`, total+1, sid); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cp := compact(t, bus, sid)
	if cp.ThroughSeq != total || cp.Decisions[len(cp.Decisions)-1].Body != fmt.Sprintf("d%d", total) {
		t.Fatalf("checkpoint ends at %d", cp.ThroughSeq)
	}
	seen := len(cp.Decisions)
	for page := 1; page <= cp.ArchivePages; page++ {
		entries, err := bus.Archived(sid, page)
		if err != nil {
			t.Fatal(err)
		}
		if page == 1 && entries[0].Body != "d1" {
			t.Fatalf("first archived decision = %s", entries[0].Body)
		}
		seen += len(entries)
	}
	if seen != total || len(cp.Decisions) > 100 {
		t.Fatalf("kept %d of %d decisions, %d inline", seen, total, len(cp.Decisions))
	}
	if _, err := bus.Archived(sid, cp.ArchivePages+1); err == nil {
		t.Fatal("a missing archive page was returned")
	}
}

func TestBusBudgetCoversWhatItLeavesOut(t *testing.T) {
	st, bus, _ := openBus(t)
	busBudgetCoversWhatItLeavesOut(t, st, bus)
}

func busBudgetCoversWhatItLeavesOut(t *testing.T, st *store.Store, bus *streams.Bus) {
	sid := streams.CaseStreamID("budget")
	publish(t, bus, sid, streams.AgentMessage{Kind: streams.KindDecision, Body: "early decision"})
	for i := 1; i <= 30; i++ {
		msg := finding(i)
		msg.Body += " " + strings.Repeat("x", 200)
		publish(t, bus, sid, msg)
	}
	const budget = 3000
	got := read(t, bus, sid, "small", streams.ReadOptions{ContextBudgetBytes: budget})
	if !got.BudgetTrimmed || got.Checkpoint == nil || got.NextSeq != 31 || got.Checkpoint.ThroughSeq < 31 {
		t.Fatalf("read = trimmed %v, next %d, checkpoint %+v", got.BudgetTrimmed, got.NextSeq, got.Checkpoint)
	}
	if entryBodies(got.Checkpoint.Decisions) != "early decision" || got.Checkpoint.LeftOut["open_findings"] == 0 {
		t.Fatalf("checkpoint dropped without saying so: %+v", got.Checkpoint.LeftOut)
	}
	if last := got.Messages[len(got.Messages)-1]; last.Key != "f30" {
		t.Fatalf("newest message = %s", last.Key)
	}
	raw, _ := json.Marshal(got.Checkpoint)
	used := len(raw)
	for _, msg := range got.Messages {
		item, _ := json.Marshal(msg)
		used += len(item)
	}
	if used > budget {
		t.Fatalf("read used %d of %d bytes", used, budget)
	}
	head, err := st.GetStreamCheckpointHead(sid)
	if err != nil || head == nil {
		t.Fatalf("no stored checkpoint covers the trimmed messages: %v", err)
	}
	if _, err := bus.Commit(sid, "small", got.NextSeq, ""); err != nil {
		t.Fatal(err)
	}
	if got := read(t, bus, sid, "small", streams.ReadOptions{ContextBudgetBytes: budget}); len(got.Messages) != 0 || got.Checkpoint != nil {
		t.Fatalf("a caught-up consumer got %d messages", len(got.Messages))
	}
	// A closed stream takes no checkpoint, so the read builds one in memory.
	closed := streams.CaseStreamID("closed")
	for i := 1; i <= 30; i++ {
		publish(t, bus, closed, streams.AgentMessage{Kind: streams.KindDecision, Body: strings.Repeat("y", 200)})
	}
	if err := bus.Local.CloseStream(context.Background(), closed); err != nil {
		t.Fatal(err)
	}
	if got := read(t, bus, closed, "late", streams.ReadOptions{ContextBudgetBytes: budget}); !got.BudgetTrimmed || got.Checkpoint == nil || got.Checkpoint.ThroughSeq != 30 {
		t.Fatalf("closed stream = %+v", got.Checkpoint)
	}
	// A backlog that fits comes back whole.
	if got := read(t, bus, closed, "roomy", streams.ReadOptions{ContextBudgetBytes: 1 << 20}); got.BudgetTrimmed || len(got.Messages) != 30 {
		t.Fatalf("roomy read = %d messages", len(got.Messages))
	}
}

func TestBusKeyedReadsAndReset(t *testing.T) {
	_, bus, _ := openBus(t)
	sid := streams.CaseStreamID("keyed")
	publish(t, bus, sid, finding(1), finding(1), streams.AgentMessage{Kind: streams.KindDecision, Key: "k", Body: "d1"}, streams.AgentMessage{Kind: streams.KindDecision, Key: "k", Body: "d2"})
	for _, opts := range []streams.ReadOptions{{CompactKeyed: true}, {CompactKeyed: true, ContextBudgetBytes: 1 << 20}} {
		if got := read(t, bus, sid, "r", opts); bodies(got.Messages) != "m1,d1,d2" {
			t.Fatalf("keyed read = %s", bodies(got.Messages))
		}
	}
	compact(t, bus, sid)
	publish(t, bus, sid, finding(2))
	if _, err := bus.Commit(sid, "r", 6, ""); err != nil {
		t.Fatal(err)
	}
	if err := bus.Reset(sid, "r"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, bus, sid, "r", streams.ReadOptions{}); got.Checkpoint == nil || bodies(got.Messages) != "m2" {
		t.Fatalf("after reset = %s", bodies(got.Messages))
	}
}

func TestBusRetentionKeepsUnreadAndReportsWhatIsGone(t *testing.T) {
	st, bus, _ := openBus(t)
	busRetentionKeepsUnreadAndReportsWhatIsGone(t, st, bus)
}

func busRetentionKeepsUnreadAndReportsWhatIsGone(t *testing.T, st *store.Store, bus *streams.Bus) {
	sid := streams.DomainStreamID("retail")
	for i := 1; i <= 6; i++ {
		msg := finding(i)
		msg.CreatedAt = clock.Format(busStart.Add(time.Duration(i) * time.Hour))
		publish(t, bus, sid, msg)
	}
	commit := func(consumer string, seq int64, at time.Time) {
		if _, err := bus.Commit(sid, consumer, seq, clock.Format(at)); err != nil {
			t.Fatal(err)
		}
	}
	policy := store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}
	now := busStart.Add(72 * time.Hour)
	retain := func(want int64) {
		t.Helper()
		if _, err := st.Retain(policy, now); err != nil {
			t.Fatal(err)
		}
		if got, err := st.GetStream(sid); err != nil || got.PrunedThrough+1 != want {
			t.Fatalf("deleted through %d, want everything before %d (%v)", got.PrunedThrough, want, err)
		}
	}
	commit("active", 2, now)
	commit("abandoned", 1, now.Add(-30*24*time.Hour))
	retain(3)

	// Nothing committed yet and no checkpoint: the read says that messages are gone.
	first := read(t, bus, sid, "first", streams.ReadOptions{})
	if !first.Truncated || bodies(first.Messages) != "m3,m4,m5,m6" || first.EarliestOffset != store.FormatStreamOffset(3) {
		t.Fatalf("first read after deletion = %+v", first)
	}
	back := read(t, bus, sid, "abandoned", streams.ReadOptions{})
	if !back.Truncated || bodies(back.Messages) != "m3,m4,m5,m6" {
		t.Fatalf("returning consumer = %+v", back)
	}

	cp := compact(t, bus, sid)
	commit("active", 4, now)
	retain(5)
	back = read(t, bus, sid, "abandoned", streams.ReadOptions{})
	if !back.Truncated || back.Checkpoint == nil || back.CheckpointOffset != cp.Offset || len(back.Messages) != 0 {
		t.Fatalf("returning consumer with a checkpoint = %+v", back)
	}
	if got := read(t, bus, sid, "first", streams.ReadOptions{}); got.Truncated || got.Checkpoint == nil {
		t.Fatalf("a first read from the checkpoint misses nothing: %+v", got)
	}
}

func TestBusReportsAStreamWhoseMessagesAreAllGone(t *testing.T) {
	st, bus, _ := openBus(t)
	sid := streams.DomainStreamID("empty")
	old := finding(1)
	old.CreatedAt = clock.Format(busStart)
	newer := finding(2)
	newer.CreatedAt = old.CreatedAt
	publish(t, bus, sid, old, newer)
	if _, err := st.Retain(store.RetentionPolicy{EventsTTL: time.Hour, ArchiveDir: t.TempDir()}, busStart.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got := read(t, bus, sid, "late", streams.ReadOptions{})
	if !got.Truncated || got.NextSeq != 2 || got.EarliestOffset != store.FormatStreamOffset(3) {
		t.Fatalf("read = %+v", got)
	}
	if err := bus.Drain(context.Background(), sid, "late", streams.ReadOptions{}, func(page streams.ConsumerReadResult) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, bus, sid, "late", streams.ReadOptions{}); got.Truncated {
		t.Fatal("the gap was reported again after it was handled")
	}
}

func TestBusAsOfNeverShowsTheFuture(t *testing.T) {
	st, bus, _ := openBus(t)
	busAsOfNeverShowsTheFuture(t, st, bus)
}

func busAsOfNeverShowsTheFuture(t *testing.T, _ *store.Store, bus *streams.Bus) {
	sid := streams.CaseStreamID("asof")
	at := func(h int) string { return clock.Format(busStart.Add(time.Duration(h) * time.Hour)) }
	for i := 1; i <= 3; i++ {
		msg := finding(i)
		msg.CreatedAt = at(i)
		publish(t, bus, sid, msg)
	}
	// This checkpoint holds m3, so a read as of hour 2 must not use it.
	compact(t, bus, sid)
	for _, opts := range []streams.ReadOptions{{AsOf: at(2)}, {AsOf: busStart.Add(2 * time.Hour).Format(time.RFC3339)}, {AsOf: at(2), ContextBudgetBytes: 1 << 20}} {
		if got := read(t, bus, sid, "backtest", opts); got.Checkpoint != nil || bodies(got.Messages) != "m1,m2" {
			t.Fatalf("as of hour 2 with %+v = %s", opts, bodies(got.Messages))
		}
	}
	if got := read(t, bus, sid, "backtest", streams.ReadOptions{AsOf: at(2), ContextBudgetBytes: 150}); !got.BudgetTrimmed || got.Checkpoint == nil || got.Checkpoint.ThroughSeq != 2 {
		t.Fatalf("small budget as of hour 2 = %+v", got.Checkpoint)
	}
	future := clock.Format(time.Now().Add(time.Hour))
	if got := read(t, bus, sid, "backtest", streams.ReadOptions{AsOf: future}); got.Checkpoint == nil {
		t.Fatal("a checkpoint from before the cutoff was not used")
	}
	if _, err := bus.ReadForConsumer(context.Background(), sid, "backtest", streams.ReadOptions{AsOf: "yesterday"}); err == nil {
		t.Fatal("an unreadable cutoff was accepted")
	}
}

func TestBusRefusesSealedDataBetweenDomains(t *testing.T) {
	_, bus, _ := openBus(t)
	ctx := context.Background()
	topic := bus.TopicStreamID("patterns.validated")
	for name, msg := range map[string]streams.AgentMessage{
		"ground truth": {Payload: map[string]any{"ground_truth": 1}},
		"spaced name":  {Payload: map[string]any{"Ground Truth": 1}},
		"holdout":      {Payload: map[string]any{"holdout": []int{1}}},
		"is_correct":   {Payload: map[string]any{"is_correct": true}},
		"typed slice":  {Payload: map[string]any{"rows": []map[string]any{{"expected": 3}}}},
		"json text":    {Body: `{"rows":[{"answer_key":"x"}]}`},
	} {
		msg.Kind = streams.KindPatternShared
		if _, err := bus.Publish(ctx, topic, msg); err == nil {
			t.Errorf("%s crossed to other domains", name)
		}
	}
	sealed := []byte(`{"kind":"pattern_shared","payload":{"expected_answer":1}}`)
	if _, err := bus.Local.Append(ctx, topic, sealed, model.StreamAppend{}); err == nil {
		t.Error("a raw append crossed to other domains")
	}
	remote := streams.NewHTTP("http://127.0.0.1:1", "")
	if _, err := remote.Append(ctx, topic, sealed, model.StreamAppend{}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("remote append: %v", err)
	}
	if _, _, err := remote.Create(ctx, topic, "", false, sealed); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("remote create: %v", err)
	}
	// The same field is fine inside one case, and a clean pattern crosses.
	publish(t, bus, streams.CaseStreamID("c"), streams.AgentMessage{Kind: streams.KindFinding, Payload: map[string]any{"expected": 1}})
	publish(t, bus, topic, streams.AgentMessage{Kind: streams.KindPatternShared, Key: "p", Body: "stockouts rise before holidays"})
}

func TestBusKeepsTenantsApart(t *testing.T) {
	st, bus, _ := openBus(t)
	busKeepsTenantsApart(t, st, bus)
}

func busKeepsTenantsApart(t *testing.T, _ *store.Store, bus *streams.Bus) {
	topic := "domains/shared-id/events"
	views := map[string]*streams.Bus{}
	suffix := fmt.Sprintf("-%d", time.Now().UnixNano())
	a, b := "tenant-a"+suffix, "tenant-b"+suffix
	for _, tenant := range []string{a, b} {
		views[tenant] = bus.For(store.WithTenant(context.Background(), tenant))
		publish(t, views[tenant], topic, streams.AgentMessage{Kind: streams.KindPatternShared, Key: "p", Body: "from " + tenant})
		compact(t, views[tenant], topic)
	}
	if _, err := views[a].Commit(topic, "reader", 2, ""); err != nil {
		t.Fatal(err)
	}
	for tenant, view := range views {
		got := read(t, view, topic, "other", streams.ReadOptions{})
		if got.Checkpoint == nil || entryBodies(got.Checkpoint.Patterns) != "from "+tenant {
			t.Errorf("%s read %+v", tenant, got.Checkpoint)
		}
	}
	if got := read(t, views[b], topic, "reader", streams.ReadOptions{}); got.CommittedSeq != 0 {
		t.Errorf("tenant-b sees tenant-a's offset %d", got.CommittedSeq)
	}
}

func TestBusMirrorsToARemoteServerAndKeepsWorkingWithoutIt(t *testing.T) {
	st, _, _ := openBus(t)
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			got = append(got, r.URL.Path+" "+string(raw))
		}
	}))
	bus := (&streams.Bus{Local: streams.NewLocal(st), Mirror: streams.NewHTTP(srv.URL, "")}).For(store.WithTenant(context.Background(), "t1"))
	sid := streams.CaseStreamID("remote")
	publish(t, bus, sid, finding(1))
	srv.Close()
	publish(t, bus, sid, finding(2))
	if len(got) != 1 || !strings.Contains(got[0], `"m1"`) || !strings.HasPrefix(got[0], "/tenants/") {
		t.Fatalf("remote copy = %v", got)
	}
	if page := read(t, bus, sid, "a", streams.ReadOptions{}); bodies(page.Messages) != "m1,m2" {
		t.Fatalf("local messages = %s", bodies(page.Messages))
	}
}

func TestBusRefusesIncompleteUse(t *testing.T) {
	_, bus, _ := openBus(t)
	ctx := context.Background()
	for _, msg := range []streams.AgentMessage{{}, {Kind: streams.KindCheckpoint}} {
		if _, err := bus.Publish(ctx, "cases/x", msg); err == nil {
			t.Errorf("published %+v", msg)
		}
	}
	if _, err := bus.ReadForConsumer(ctx, "cases/none", "a", streams.ReadOptions{}); err == nil {
		t.Error("read a stream that does not exist")
	}
	if _, err := bus.CompactCheckpoint(ctx, "cases/none", ""); err == nil {
		t.Error("compacted a stream that does not exist")
	}
	none := (&streams.Bus{}).For(ctx)
	_, publishErr := none.Publish(ctx, "x", finding(1))
	_, readErr := none.ReadForConsumer(ctx, "x", "a", streams.ReadOptions{})
	_, commitErr := none.Commit("x", "a", 1, "")
	_, compactErr := none.CompactCheckpoint(ctx, "x", "")
	_, archiveErr := none.Archived("x", 1)
	for _, err := range []error{publishErr, readErr, commitErr, compactErr, archiveErr, none.Reset("x", "a")} {
		if err == nil {
			t.Error("a bus without a store reported success")
		}
	}
}

func TestPostgresBus(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	base, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	for name, run := range map[string]func(*testing.T, *store.Store, *streams.Bus){
		"concurrent": busConcurrentWritersAndCompactorsLoseNothing,
		"state":      busCheckpointKeepsStateAndClosesWhatWasAnswered,
		"race":       busFirstReadKeepsMessagesWrittenDuringCompaction,
		"budget":     busBudgetCoversWhatItLeavesOut,
		"retention":  busRetentionKeepsUnreadAndReportsWhatIsGone,
		"as of":      busAsOfNeverShowsTheFuture,
		"tenants":    busKeepsTenantsApart,
		"timeouts":   func(t *testing.T, _ *store.Store, bus *streams.Bus) { unansweredTimesOut(t, bus) },
		"claims":     func(t *testing.T, _ *store.Store, bus *streams.Bus) { oneAgentGetsTheWork(t, bus) },
		"board":      func(t *testing.T, _ *store.Store, bus *streams.Bus) { boardPostsAtTheSameTimeKeepTheirNumbers(t, bus) },
	} {
		t.Run(name, func(t *testing.T) {
			st := base.For(store.WithTenant(context.Background(), fmt.Sprintf("bus-%d", time.Now().UnixNano())))
			run(t, st, streams.NewBus(streams.NewLocal(st)))
		})
	}
}
