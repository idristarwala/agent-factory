package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

// A case board is the posts on the stream of its case. Posts carry their number on
// the board and are kept as long as the case, unlike the events around them.

// BoardPost is one post to append to a board.
type BoardPost struct {
	// MessageID makes the append safe to repeat.
	MessageID string
	At        string
	// Body encodes the post once its number on the board is known.
	Body func(boardSeq int) ([]byte, error)
	// With runs in the same transaction, only when the post is new.
	With func(tx *sql.Tx) error
	// Tail and DeadlineAt are those of model.StreamAppend.
	Tail       *int64
	DeadlineAt string
}

// AppendBoardPost appends a post to the stream. When a post with the same id is
// there already, it returns that one and changes nothing. A closed stream still
// takes posts, because people comment on finished cases.
func (s *Store) AppendBoardPost(streamID string, post BoardPost) (model.StreamMessage, bool, error) {
	if post.MessageID == "" || post.Body == nil {
		return model.StreamMessage{}, false, fmt.Errorf("a board post needs an id and a body")
	}
	if _, _, err := s.EnsureStream(streamID, "", post.At); err != nil {
		return model.StreamMessage{}, false, err
	}
	var out model.StreamMessage
	var duplicate bool
	err := s.Tx(func(tx *sql.Tx) error {
		out, duplicate = model.StreamMessage{}, false
		if err := s.lockStreamTx(tx, streamID); err != nil {
			return err
		}
		const columns = `SELECT seq, offset_token, body, created_at FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND message_id = ?`
		find := func() error {
			out.StreamID = streamID
			return tx.QueryRow(s.q(columns), s.currentTenantID(), streamID, post.MessageID).Scan(&out.Seq, &out.Offset, &out.Body, &out.CreatedAt)
		}
		if err := find(); err != sql.ErrNoRows {
			duplicate = err == nil
			return err
		}
		var last int
		if err := tx.QueryRow(s.q(`SELECT COALESCE(MAX(board_seq), 0) FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND board_seq > 0`), s.currentTenantID(), streamID).Scan(&last); err != nil {
			return err
		}
		body, err := post.Body(last + 1)
		if err != nil {
			return err
		}
		var result model.StreamAppendResult
		if err := s.appendStreamTx(tx, streamID, body, model.StreamAppend{At: post.At, MessageID: post.MessageID, BoardSeq: last + 1, Tail: post.Tail, DeadlineAt: post.DeadlineAt}, &result); err != nil {
			return err
		}
		if post.With != nil {
			if err := post.With(tx); err != nil {
				return err
			}
		}
		return find()
	})
	if err != nil {
		return model.StreamMessage{}, false, err
	}
	if !duplicate {
		s.Notify("stream", streamID)
	}
	return out, duplicate, nil
}

// lockStreamTx makes other writers of the stream wait. SQLite has one writer anyway.
func (s *Store) lockStreamTx(tx *sql.Tx, streamID string) error {
	if s.dialect != Postgres {
		return nil
	}
	var id string
	return tx.QueryRow(s.q(`SELECT id FROM durable_streams WHERE id = ? AND tenant_id = ? FOR UPDATE`), streamID, s.currentTenantID()).Scan(&id)
}

// ListBoardPosts returns the posts numbered above after, in board order.
func (s *Store) ListBoardPosts(streamID string, after int) ([]model.StreamMessage, error) {
	return s.queryStream(`SELECT seq, offset_token, body, created_at FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND board_seq > ? ORDER BY board_seq`,
		streamID, s.currentTenantID(), streamID, max(after, 0))
}

// FindStreamMessage returns the message with an id, or nil.
func (s *Store) FindStreamMessage(streamID, messageID string) (*model.StreamMessage, error) {
	got, err := s.queryStream(`SELECT seq, offset_token, body, created_at FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND message_id = ?`,
		streamID, s.currentTenantID(), streamID, messageID)
	if err != nil || len(got) == 0 {
		return nil, err
	}
	return &got[0], nil
}

// LastBoardSeq returns the number of the newest post, or 0 for an empty board.
func (s *Store) LastBoardSeq(streamID string) (int, error) {
	var last int
	err := s.reader().QueryRow(s.q(`SELECT COALESCE(MAX(board_seq), 0) FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND board_seq > 0`), s.currentTenantID(), streamID).Scan(&last)
	return last, err
}

func streamMessageIndexSQL() []string {
	return []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_stream_messages_message
			ON stream_messages (tenant_id, stream_id, message_id) WHERE message_id <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_stream_messages_board
			ON stream_messages (tenant_id, stream_id, board_seq) WHERE board_seq > 0`,
	}
}

var schemaV30Columns = []struct{ table, column, decl string }{
	{"durable_streams", "pruned_through", "BIGINT NOT NULL DEFAULT 0"},
	{"stream_messages", "message_id", "TEXT NOT NULL DEFAULT ''"},
	{"stream_messages", "board_seq", "INTEGER NOT NULL DEFAULT 0"},
}

// applySchemaV30 makes the case streams the only home of the case boards. It
// copies the posts of older cases to their streams. The old table stays as it was,
// for a rollback, and nothing writes to it.
func (s *Store) applySchemaV30() error {
	for _, item := range schemaV30Columns {
		has, err := s.hasColumn(item.table, item.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if err := s.execAll([]string{`ALTER TABLE ` + item.table + ` ADD COLUMN ` + item.column + ` ` + item.decl}); err != nil {
			return err
		}
	}
	// The migration lock already holds the SQLite write lock that Tx takes.
	return s.retryBusy(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if err := s.moveBoardsToStreams(tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	})
}

func (s *Store) moveBoardsToStreams(tx *sql.Tx) error {
	if _, err := tx.Exec(`UPDATE durable_streams SET pruned_through = COALESCE(
		(SELECT MIN(m.seq) - 1 FROM stream_messages m WHERE m.tenant_id = durable_streams.tenant_id AND m.stream_id = durable_streams.id), next_seq - 1)`); err != nil {
		return err
	}
	onStream, err := s.numberStreamedPosts(tx)
	if err != nil {
		return err
	}
	for _, stmt := range streamMessageIndexSQL() {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	posts, err := s.legacyPosts(tx)
	if err != nil {
		return err
	}
	for _, post := range posts {
		streamID := "cases/" + post.msg.CaseID
		if onStream[post.tenant+"\x1f"+streamID+"\x1f"+post.msg.ID] {
			continue
		}
		body, err := json.Marshal(map[string]any{
			"envelope": 1, "id": post.msg.ID, "kind": post.msg.Kind, "case_id": post.msg.CaseID, "author_id": post.msg.AuthorID, "author_role": post.msg.AuthorRole,
			"board_seq": post.msg.Seq, "mentions": post.msg.Mentions, "evidence_refs": post.msg.EvidenceRefs, "body": redact.Text(post.msg.Body),
			"token_usage": post.msg.TokenUsage, "created_at": post.msg.CreatedAt,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(s.q(`INSERT INTO durable_streams(id, content_type, closed, next_seq, created_at, tenant_id) VALUES (?, 'application/json', 0, 1, ?, ?) ON CONFLICT DO NOTHING`), streamID, post.msg.CreatedAt, post.tenant); err != nil {
			return err
		}
		var next int64
		if err := tx.QueryRow(s.q(`SELECT next_seq FROM durable_streams WHERE tenant_id = ? AND id = ?`), post.tenant, streamID).Scan(&next); err != nil {
			return err
		}
		if _, err := tx.Exec(s.q(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, tenant_id, message_id, board_seq) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
			streamID, next, FormatStreamOffset(next), string(body), post.msg.CreatedAt, post.tenant, post.msg.ID, post.msg.Seq); err != nil {
			return fmt.Errorf("move board post %s: %w", post.msg.ID, err)
		}
		if _, err := tx.Exec(s.q(`UPDATE durable_streams SET next_seq = ? WHERE tenant_id = ? AND id = ?`), next+1, post.tenant, streamID); err != nil {
			return err
		}
	}
	return nil
}

// numberStreamedPosts fills the new columns for posts that are on a stream already.
func (s *Store) numberStreamedPosts(tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT tenant_id, stream_id, seq, body FROM stream_messages WHERE stream_id LIKE 'cases/%' AND body LIKE '%"board_seq":%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type post struct {
		tenant, stream, id string
		seq                int64
		boardSeq           int
	}
	var posts []post
	for rows.Next() {
		var item post
		var body string
		if err := rows.Scan(&item.tenant, &item.stream, &item.seq, &body); err != nil {
			return nil, err
		}
		var head struct {
			Envelope int    `json:"envelope"`
			ID       string `json:"id"`
			BoardSeq int    `json:"board_seq"`
		}
		if err := json.Unmarshal([]byte(body), &head); err != nil || head.Envelope == 0 || head.ID == "" || head.BoardSeq == 0 {
			continue
		}
		item.id, item.boardSeq = head.ID, head.BoardSeq
		posts = append(posts, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	found := map[string]bool{}
	for _, item := range posts {
		if _, err := tx.Exec(s.q(`UPDATE stream_messages SET message_id = ?, board_seq = ? WHERE tenant_id = ? AND stream_id = ? AND seq = ?`), item.id, item.boardSeq, item.tenant, item.stream, item.seq); err != nil {
			return nil, err
		}
		found[item.tenant+"\x1f"+item.stream+"\x1f"+item.id] = true
	}
	return found, nil
}

type legacyPost struct {
	tenant string
	msg    model.CaseBoardMessage
}

func (s *Store) legacyPosts(tx *sql.Tx) ([]legacyPost, error) {
	rows, err := tx.Query(`SELECT tenant_id, id, case_id, seq, author_id, author_role, mentions, evidence_refs, kind, body, token_usage, created_at FROM case_board_messages ORDER BY tenant_id, case_id, seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legacyPost
	for rows.Next() {
		var item legacyPost
		msg := &item.msg
		var mentions, refs, usage string
		if err := rows.Scan(&item.tenant, &msg.ID, &msg.CaseID, &msg.Seq, &msg.AuthorID, &msg.AuthorRole, &mentions, &refs, &msg.Kind, &msg.Body, &usage, &msg.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(mentions), &msg.Mentions)
		_ = json.Unmarshal([]byte(refs), &msg.EvidenceRefs)
		_ = json.Unmarshal([]byte(usage), &msg.TokenUsage)
		out = append(out, item)
	}
	return out, rows.Err()
}

// MigrateDownV30 writes the posts back to the old table, where an older version
// reads them.
func (s *Store) MigrateDownV30() error {
	err := s.retryBusy(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if err := s.restoreBoardTable(tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	stmts := []string{`DROP INDEX IF EXISTS idx_stream_messages_board`, `DROP INDEX IF EXISTS idx_stream_messages_message`}
	for _, item := range schemaV30Columns {
		has, err := s.hasColumn(item.table, item.column)
		if err != nil {
			return err
		}
		if has {
			stmts = append(stmts, `ALTER TABLE `+item.table+` DROP COLUMN `+item.column)
		}
	}
	return s.execAll(stmts)
}

func (s *Store) restoreBoardTable(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT tenant_id, stream_id, body FROM stream_messages WHERE board_seq > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var posts []legacyPost
	for rows.Next() {
		var item legacyPost
		var stream, body string
		if err := rows.Scan(&item.tenant, &stream, &body); err != nil {
			return err
		}
		post := struct {
			*model.CaseBoardMessage
			BoardSeq int `json:"board_seq"`
		}{CaseBoardMessage: &item.msg}
		if err := json.Unmarshal([]byte(body), &post); err != nil {
			return err
		}
		item.msg.Seq, item.msg.CaseID = post.BoardSeq, strings.TrimPrefix(stream, "cases/")
		posts = append(posts, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close()
	for _, item := range posts {
		msg := item.msg
		mentions, _ := json.Marshal(append([]string{}, msg.Mentions...))
		refs, _ := json.Marshal(append([]string{}, msg.EvidenceRefs...))
		usage, _ := json.Marshal(msg.TokenUsage)
		if _, err := tx.Exec(s.q(`INSERT INTO case_board_messages(id, case_id, seq, author_id, author_role, mentions, evidence_refs, kind, body, token_usage, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`),
			msg.ID, msg.CaseID, msg.Seq, msg.AuthorID, msg.AuthorRole, string(mentions), string(refs), msg.Kind, msg.Body, string(usage), msg.CreatedAt, item.tenant); err != nil {
			return err
		}
	}
	return nil
}
