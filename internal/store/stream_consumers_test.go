package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
)

func consumerStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "consumers.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestStreamConsumerOffsets(t *testing.T) {
	st := consumerStore(t)
	if _, err := st.CommitStreamConsumerOffset("", "a", 1, ""); err == nil {
		t.Fatal("an offset without a stream was saved")
	}
	for _, seq := range []int64{3, 1, -5} {
		got, err := st.CommitStreamConsumerOffset("s", "a", seq, "")
		if err != nil || got.Seq != 3 || !got.Active || got.UpdatedAt == "" {
			t.Fatalf("after %d: %+v, %v", seq, got, err)
		}
	}
	if _, err := st.CommitStreamConsumerOffset("s", "b", 2, ""); err != nil {
		t.Fatal(err)
	}
	active := func() (names string) {
		recs, err := st.StreamConsumers("s")
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range recs {
			if rec.Active {
				names += rec.ConsumerID
			}
		}
		return names
	}
	if err := st.DeactivateStreamConsumers("s", "a", "nobody"); err != nil || active() != "b" {
		t.Fatalf("active after one left: %q, %v", active(), err)
	}
	if err := st.DeactivateStreamConsumers("s"); err != nil || active() != "" {
		t.Fatalf("active after all left: %q, %v", active(), err)
	}
	// Reading on makes a consumer active again.
	if _, err := st.CommitStreamConsumerOffset("s", "b", 4, ""); err != nil || active() != "b" {
		t.Fatalf("active after a return: %q, %v", active(), err)
	}
	other := st.For(WithTenant(context.Background(), "other"))
	if got, err := other.GetStreamConsumerOffset("s", "b"); err != nil || got != nil {
		t.Fatalf("another tenant read %+v, %v", got, err)
	}
	if err := other.ResetStreamConsumerOffset("s", "b"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetStreamConsumerOffset("s", "b"); err != nil || got == nil {
		t.Fatalf("another tenant reset the offset: %v", err)
	}
}

func TestStreamsToCompactCountsSinceTheLastCheckpoint(t *testing.T) {
	st := consumerStore(t)
	for _, id := range []string{"cases/a", "cases/closed", "events"} {
		if _, _, err := st.EnsureStream(id, "", ""); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			if _, err := st.AppendStream(id, []byte(`{}`), model.StreamAppend{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.CloseStream("cases/closed", ""); err != nil {
		t.Fatal(err)
	}
	due := func(backlog int64) int {
		ids, err := st.StreamsToCompact(backlog, "cases/")
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}
	if due(3) != 1 || due(4) != 0 {
		t.Fatalf("due %d and %d", due(3), due(4))
	}
	if _, err := st.AppendStreamCheckpoint("cases/a", 0, 3, []byte(`{}`), []model.StreamArchivePage{{StreamID: "cases/a", Page: 1, Entries: []any{"x"}}}, clock.Format(time.Now())); err != nil {
		t.Fatal(err)
	}
	if due(1) != 0 {
		t.Fatal("a fresh checkpoint is due again")
	}
	if page, err := st.GetStreamArchivePage("cases/a", 1); err != nil || page == nil || len(page.Entries) != 1 {
		t.Fatalf("archive page %+v, %v", page, err)
	}
	if _, err := st.AppendStreamCheckpoint("cases/none", 0, 0, []byte(`{}`), nil, ""); err == nil {
		t.Fatal("a checkpoint went to a stream that does not exist")
	}
}

// A page is 1,000 rows, so this covers an archive that needs more than one.
func TestRetentionArchivesLongStreams(t *testing.T) {
	st := consumerStore(t)
	if _, _, err := st.EnsureStream("events", "", ""); err != nil {
		t.Fatal(err)
	}
	old := clock.Format(time.Now().Add(-48 * time.Hour))
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 1500; i++ {
		if _, err := tx.Exec(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, tenant_id) VALUES ('events', ?, ?, '{}', ?, '')`, i, FormatStreamOffset(i), old); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	res, err := st.Retain(RetentionPolicy{EventsTTL: time.Hour, ArchiveDir: t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, r := range res {
		if r.Kind == "stream_messages" {
			rows = r.Rows
		}
	}
	if rows != 1500 {
		t.Fatalf("archived %d rows", rows)
	}
}
