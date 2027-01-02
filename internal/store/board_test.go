package store_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func appendPost(st *store.Store, caseID, id, text, at string) (model.StreamMessage, error) {
	got, _, err := st.AppendBoardPost("cases/"+caseID, store.BoardPost{MessageID: id, At: at, Body: func(int) ([]byte, error) {
		return json.Marshal(map[string]string{"text": text})
	}})
	return got, err
}

// dropStream removes a stream from every tenant. Before schema 24 two tenants could
// not share a stream id, so tests that roll back further would fail on it.
func dropStream(t *testing.T, st *store.Store, stream string) {
	t.Helper()
	for _, query := range []string{`DELETE FROM stream_messages WHERE stream_id = '`, `DELETE FROM durable_streams WHERE id = '`} {
		if _, err := st.DB().Exec(query + stream + `'`); err != nil {
			t.Fatal(err)
		}
	}
}

func postIDs(t *testing.T, st *store.Store, stream string) string {
	t.Helper()
	posts, err := st.ListBoardPosts(stream, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, post := range posts {
		var head struct {
			ID       string `json:"id"`
			BoardSeq int    `json:"board_seq"`
			Body     string `json:"body"`
		}
		if err := json.Unmarshal([]byte(post.Body), &head); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d:%s:%s", head.BoardSeq, head.ID, head.Body))
	}
	return strings.Join(out, " ")
}

func TestBoardPostsAreNumberedOnceAndKept(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		stream := fmt.Sprintf("cases/posts-%d", time.Now().UnixNano())
		old := clock.Format(time.Now().Add(-48 * time.Hour))
		ran := 0
		post := func(id string, with func(*sql.Tx) error) (bool, error) {
			_, duplicate, err := st.AppendBoardPost(stream, store.BoardPost{MessageID: id, At: old, With: with, Body: func(n int) ([]byte, error) {
				return json.Marshal(map[string]any{"id": id, "board_seq": n, "body": "x"})
			}})
			return duplicate, err
		}
		count := func(*sql.Tx) error { ran++; return nil }
		if _, err := st.AppendStream(stream, []byte(`{"kind":"event"}`), model.StreamAppend{}); err == nil {
			t.Fatal("an append made the stream")
		}
		for _, id := range []string{"a", "b", "a"} {
			if duplicate, err := post(id, count); err != nil || duplicate != (ran == 2 && id == "a") {
				t.Fatalf("%s post %s duplicate=%v %v", dsn, id, duplicate, err)
			}
		}
		if ran != 2 {
			t.Fatalf("%s the step with the post ran %d times", dsn, ran)
		}
		// When the step fails there is no post either.
		if _, err := post("c", func(*sql.Tx) error { return errors.New("no") }); err == nil {
			t.Fatal("a failed step passed")
		}
		if _, err := st.AppendStream(stream, []byte(`{"kind":"event"}`), model.StreamAppend{At: old}); err != nil {
			t.Fatal(err)
		}
		if err := st.CloseStream(stream, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendStream(stream, []byte(`{"kind":"event"}`), model.StreamAppend{}); err == nil {
			t.Fatal("a closed stream took an event")
		}
		if _, err := post("d", nil); err != nil {
			t.Fatalf("%s a finished case takes no posts: %v", dsn, err)
		}
		if err := st.ReopenStream(stream); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendStream(stream, []byte(`{"kind":"event"}`), model.StreamAppend{}); err != nil {
			t.Fatalf("%s a reopened stream takes no events: %v", dsn, err)
		}
		// Retention deletes the old event and keeps the posts.
		if _, err := st.Retain(store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := postIDs(t, st, stream); got != "1:a:x 2:b:x 3:d:x" {
			t.Fatalf("%s board %q", dsn, got)
		}
		all, err := st.ListStreamMessages(stream, 0, 0)
		head, headErr := st.GetStream(stream)
		if err != nil || headErr != nil || len(all) != 4 || head.PrunedThrough != 3 {
			t.Fatalf("%s %d messages, pruned through %d (%v %v)", dsn, len(all), head.PrunedThrough, err, headErr)
		}
		_ = st.Close()
	}
}

func TestOldBoardsMoveToTheStreamAndBack(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Rollback(29); err != nil {
			t.Fatal(err)
		}
		caseID := fmt.Sprintf("old-%d", time.Now().UnixNano())
		stream := "cases/" + caseID
		exec := func(query string, args ...any) {
			t.Helper()
			if st.Dialect() == store.Postgres {
				for n := 1; strings.Contains(query, "?"); n++ {
					query = strings.Replace(query, "?", fmt.Sprintf("$%d", n), 1)
				}
			}
			if _, err := st.DB().Exec(query, args...); err != nil {
				t.Fatal(err)
			}
		}
		const at = "2026-01-01T00:00:00.000000000Z"
		for i, tenant := range []string{"", "", "acme"} {
			seq := i%2 + 1
			exec(`INSERT INTO case_board_messages(id, case_id, seq, author_id, author_role, mentions, evidence_refs, kind, body, token_usage, created_at, tenant_id) VALUES (?, ?, ?, 'm', 'matcher', '["x"]', '[]', 'finding', ?, '{"total_tokens":7}', ?, ?)`,
				fmt.Sprintf("%s-%d", caseID, i), caseID, seq, fmt.Sprintf("post %d", i), at, tenant)
		}
		// The first post is on the stream already, after an event.
		exec(`INSERT INTO durable_streams(id, content_type, closed, next_seq, created_at, tenant_id) VALUES (?, 'application/json', 0, 3, ?, '')`, stream, at)
		exec(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, tenant_id) VALUES (?, 1, ?, '{"kind":"event"}', ?, '')`, stream, store.FormatStreamOffset(1), at)
		exec(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, tenant_id) VALUES (?, 2, ?, ?, ?, '')`, stream, store.FormatStreamOffset(2), fmt.Sprintf(`{"envelope":1,"id":"%s-0","kind":"finding","board_seq":1,"body":"post 0"}`, caseID), at)
		want := fmt.Sprintf("1:%[1]s-0:post 0 2:%[1]s-1:post 1", caseID)
		check := func(when string) {
			t.Helper()
			if got := postIDs(t, st, stream); got != want {
				t.Fatalf("%s %s: board %q, want %q", dsn, when, got, want)
			}
			if got := postIDs(t, st.For(store.WithTenant(t.Context(), "acme")), stream); got != fmt.Sprintf("1:%s-2:post 2", caseID) {
				t.Fatalf("%s %s: other tenant's board %q", dsn, when, got)
			}
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		check("after the upgrade")
		_, _, err = st.AppendBoardPost(stream, store.BoardPost{MessageID: caseID + "-new", At: at, Body: func(n int) ([]byte, error) {
			return json.Marshal(map[string]any{"envelope": 1, "id": caseID + "-new", "kind": "steer", "author_id": "o", "author_role": "owner", "board_seq": n, "body": "new"})
		}})
		if err != nil {
			t.Fatal(err)
		}
		want += fmt.Sprintf(" 3:%s-new:new", caseID)
		if err := st.Rollback(29); err != nil {
			t.Fatal(err)
		}
		var rows, seq int
		var body string
		if err := st.DB().QueryRow(`SELECT COUNT(*), MAX(seq) FROM case_board_messages WHERE case_id = '`+caseID+`' AND tenant_id = ''`).Scan(&rows, &seq); err != nil || rows != 3 || seq != 3 {
			t.Fatalf("%s after the rollback the old table has %d posts up to %d (%v)", dsn, rows, seq, err)
		}
		if err := st.DB().QueryRow(`SELECT body FROM case_board_messages WHERE id = '` + caseID + `-new'`).Scan(&body); err != nil || body != "new" {
			t.Fatalf("%s rolled back post %q (%v)", dsn, body, err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		check("after the second upgrade")
		dropStream(t, st, stream)
		exec(`DELETE FROM case_board_messages WHERE case_id = ?`, caseID)
		_ = st.Close()
	}
}

func TestAWatchSignalsOnlyItsOwnThing(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/watch.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mine, stop := st.Watch("stream", "cases/mine")
	other := st.For(store.WithTenant(t.Context(), "acme"))
	// A busy neighbour must not crowd out the one signal that counts.
	for i := range 50 {
		st.Notify("stream", fmt.Sprintf("cases/%d", i))
	}
	other.Notify("stream", "cases/mine")
	select {
	case <-mine:
		t.Fatal("woken for something else")
	default:
	}
	st.Notify("stream", "cases/mine")
	select {
	case <-mine:
	default:
		t.Fatal("no signal")
	}
	stop()
	stop()
	if n := st.Watchers("stream", "cases/mine"); n != 0 {
		t.Fatalf("%d watches left", n)
	}
	st.Notify("stream", "cases/mine")
}

func TestTheOldBoardTableCanGoAndComeBack(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.MigrateDownV9(); err != nil {
			t.Fatalf("%s down: %v", dsn, err)
		}
		_ = st.Close()
		if st, err = store.Open(dsn); err != nil {
			t.Fatal(err)
		}
		if version, err := st.SchemaVersion(); err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema version %s after reopen (%v)", dsn, version, err)
		}
		_ = st.Close()
	}
}
