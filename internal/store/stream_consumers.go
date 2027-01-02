package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/answerkey"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	streamConsumerKind   = "stream_consumer"
	streamCheckpointKind = "stream_checkpoint"
	streamArchiveKind    = "stream_archive"
	streamDeadlineKind   = "stream_deadline"

	// TopicPrefix starts the id of every stream that the domains of a tenant share.
	// The tenant comes next, then the topic.
	TopicPrefix = "topics/"

	defaultConsumerIdle = 7 * 24 * time.Hour
)

// ErrCheckpointMoved means another writer added a checkpoint first.
var ErrCheckpointMoved = errors.New("another checkpoint was written first")

// ErrStreamMoved means another writer appended to the stream first.
var ErrStreamMoved = errors.New("another message was written first")

// StreamDeadlinesDue lists the deadlines up to now, the earliest first.
func (s *Store) StreamDeadlinesDue(now string, limit int) ([]model.StreamDeadline, error) {
	// The ids start with the time, so they sort by it.
	raw, err := s.ListAfter(streamDeadlineKind, "", limit)
	if err != nil {
		return nil, err
	}
	var due []model.StreamDeadline
	for _, item := range raw {
		at, err := Decode[model.StreamDeadline](item)
		if err != nil {
			return nil, err
		}
		if at.DeadlineAt > now {
			break
		}
		due = append(due, at)
	}
	return due, nil
}

// DropStreamDeadline forgets a deadline that was dealt with.
func (s *Store) DropStreamDeadline(id string) error { return s.DeleteRecord(streamDeadlineKind, id) }

// TopicStreamID names the stream of a topic. Tenants cannot share one.
func TopicStreamID(tenant, topic string) string {
	if tenant == "" {
		tenant = "default"
	}
	return TopicPrefix + url.PathEscape(tenant) + "/" + strings.TrimSpace(topic)
}

// refuseTopic refuses a message to a topic of another tenant, and one that topics
// may not carry.
func (s *Store) refuseTopic(streamID string, body []byte) error {
	id := strings.TrimLeft(streamID, "/")
	if strings.HasPrefix(id, TopicPrefix) && !strings.HasPrefix(id, TopicStreamID(s.currentTenantID(), "")) {
		return fmt.Errorf("topic %s belongs to another tenant", streamID)
	}
	return RefuseSealed(streamID, body)
}

// RefuseSealed refuses a message that would carry an answer key or held-out data
// to another domain. It reads the stored bytes, so no Go type can hide a field.
func RefuseSealed(streamID string, body []byte) error {
	if !strings.HasPrefix(strings.TrimLeft(streamID, "/"), TopicPrefix) || len(body) == 0 {
		return nil
	}
	name, err := answerkey.Find(body)
	if err != nil {
		return fmt.Errorf("topic message refused: it is not JSON: %w", err)
	}
	if name != "" {
		return fmt.Errorf("topic message refused: field %q may hold an answer or held-out data", name)
	}
	return nil
}

func streamConsumerRecordID(streamID, consumerID string) string {
	return streamID + "::" + consumerID
}

// CommitStreamConsumerOffset records the last message a consumer has acted on.
// An offset never moves back; ResetStreamConsumerOffset starts over.
func (s *Store) CommitStreamConsumerOffset(streamID, consumerID string, seq int64, at string) (model.StreamConsumerOffset, error) {
	streamID, consumerID = strings.TrimSpace(streamID), strings.TrimSpace(consumerID)
	if streamID == "" || consumerID == "" {
		return model.StreamConsumerOffset{}, fmt.Errorf("stream_id and consumer_id are required")
	}
	if at == "" {
		at = clock.Format(clock.Real{}.Now())
	}
	id := streamConsumerRecordID(streamID, consumerID)
	var out model.StreamConsumerOffset
	err := s.Tx(func(tx *sql.Tx) error {
		next := max(seq, 0)
		raw, err := s.GetTxForUpdate(tx, streamConsumerKind, id)
		if err != nil {
			return err
		}
		if raw != nil {
			existing, err := Decode[model.StreamConsumerOffset](raw)
			if err != nil {
				return err
			}
			next = max(next, existing.Seq)
		}
		out = model.StreamConsumerOffset{
			ID: id, TenantID: s.currentTenantID(), StreamID: streamID, ConsumerID: consumerID,
			Seq: next, Offset: FormatStreamOffset(next), Active: true, UpdatedAt: at,
		}
		return s.PutTx(tx, streamConsumerKind, id, out)
	})
	return out, err
}

// GetStreamConsumerOffset returns nil for a consumer that never committed or was reset.
func (s *Store) GetStreamConsumerOffset(streamID, consumerID string) (*model.StreamConsumerOffset, error) {
	return getRecord[model.StreamConsumerOffset](s, streamConsumerKind, streamConsumerRecordID(strings.TrimSpace(streamID), strings.TrimSpace(consumerID)))
}

func getRecord[T any](s *Store, kind, id string) (*T, error) {
	raw, err := s.Get(kind, id)
	if err != nil || raw == nil {
		return nil, err
	}
	rec, err := Decode[T](raw)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ResetStreamConsumerOffset makes the consumer's next read a first read.
func (s *Store) ResetStreamConsumerOffset(streamID, consumerID string) error {
	return s.deleteStreamConsumer(streamConsumerRecordID(strings.TrimSpace(streamID), strings.TrimSpace(consumerID)))
}

func (s *Store) deleteStreamConsumer(id string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM records WHERE kind = ? AND id = ? AND tenant_id = ?`), streamConsumerKind, id, s.currentTenantID())
		return err
	})
}

// StreamConsumers lists the consumers of one stream.
func (s *Store) StreamConsumers(streamID string) ([]model.StreamConsumerOffset, error) {
	return FindTyped[model.StreamConsumerOffset](s, streamConsumerKind, "stream_id", streamID)
}

// DeactivateStreamConsumers stops the named consumers of a stream from holding
// back retention. Without names it stops all of them.
func (s *Store) DeactivateStreamConsumers(streamID string, consumerIDs ...string) error {
	recs := []model.StreamConsumerOffset{}
	if len(consumerIDs) == 0 {
		all, err := s.StreamConsumers(streamID)
		if err != nil {
			return err
		}
		recs = all
	}
	for _, id := range consumerIDs {
		rec, err := s.GetStreamConsumerOffset(streamID, id)
		if err != nil {
			return err
		}
		if rec != nil {
			recs = append(recs, *rec)
		}
	}
	for _, rec := range recs {
		if !rec.Active {
			continue
		}
		rec.Active = false
		if err := s.Put(streamConsumerKind, rec.ID, rec); err != nil {
			return err
		}
	}
	return nil
}

// ListStreamMessagesAsOf lists messages after afterSeq. With asOf it leaves out
// what was written later, so a backtest never sees the future.
func (s *Store) ListStreamMessagesAsOf(streamID string, afterSeq int64, asOf string, limit int) ([]model.StreamMessage, error) {
	if asOf == "" {
		return s.ListStreamMessages(streamID, afterSeq, limit)
	}
	return s.queryStream(`SELECT seq, offset_token, body, created_at FROM stream_messages WHERE stream_id = ? AND seq > ? AND created_at <= ? AND tenant_id = ? ORDER BY seq LIMIT ?`,
		streamID, s.streamKey(streamID), afterSeq, asOf, s.currentTenantID(), limit)
}

// ListStreamTail lists messages between afterSeq and beforeSeq, newest first. A
// beforeSeq of 0 starts at the end of the stream.
func (s *Store) ListStreamTail(streamID string, afterSeq, beforeSeq int64, asOf string, limit int) ([]model.StreamMessage, error) {
	query := `SELECT seq, offset_token, body, created_at FROM stream_messages WHERE stream_id = ? AND seq > ? AND tenant_id = ?`
	args := []any{s.streamKey(streamID), afterSeq, s.currentTenantID()}
	if beforeSeq > 0 {
		query, args = query+` AND seq < ?`, append(args, beforeSeq)
	}
	if asOf != "" {
		query, args = query+` AND created_at <= ?`, append(args, asOf)
	}
	return s.queryStream(query+` ORDER BY seq DESC LIMIT ?`, streamID, append(args, limit)...)
}

// GetStreamMessage returns one message, or nil when it is gone.
func (s *Store) GetStreamMessage(streamID string, seq int64) (*model.StreamMessage, error) {
	got, err := s.queryStream(`SELECT seq, offset_token, body, created_at FROM stream_messages WHERE stream_id = ? AND seq = ? AND tenant_id = ?`,
		streamID, s.streamKey(streamID), seq, s.currentTenantID())
	if err != nil || len(got) == 0 {
		return nil, err
	}
	return &got[0], nil
}

func (s *Store) queryStream(query, streamID string, args ...any) ([]model.StreamMessage, error) {
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.StreamMessage
	for rows.Next() {
		msg := model.StreamMessage{StreamID: streamID}
		if err := rows.Scan(&msg.Seq, &msg.Offset, &msg.Body, &msg.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// GetStreamCheckpointHead returns nil for a stream without a checkpoint.
func (s *Store) GetStreamCheckpointHead(streamID string) (*model.StreamCheckpointHead, error) {
	return getRecord[model.StreamCheckpointHead](s, streamCheckpointKind, streamID)
}

// GetStreamArchivePage returns nil for a page that does not exist.
func (s *Store) GetStreamArchivePage(streamID string, page int) (*model.StreamArchivePage, error) {
	return getRecord[model.StreamArchivePage](s, streamArchiveKind, streamArchiveID(streamID, page))
}

func streamArchiveID(streamID string, page int) string {
	return fmt.Sprintf("%s::%06d", streamID, page)
}

// AppendStreamCheckpoint writes a checkpoint, the entries it moved to the archive,
// and the pointer to it, all or nothing. prevSeq is the checkpoint it was built
// on. It returns ErrCheckpointMoved when that is no longer the newest one, so two
// compactors cannot drop each other's entries.
func (s *Store) AppendStreamCheckpoint(streamID string, prevSeq, throughSeq int64, body []byte, pages []model.StreamArchivePage, at string) (model.StreamAppendResult, error) {
	if err := s.refuseTopic(streamID, body); err != nil {
		return model.StreamAppendResult{}, err
	}
	var result model.StreamAppendResult
	err := s.Tx(func(tx *sql.Tx) error {
		result = model.StreamAppendResult{}
		// The append locks the stream, so the check below cannot race.
		if err := s.appendStreamTx(tx, streamID, body, model.StreamAppend{At: at}, &result); err != nil {
			return err
		}
		raw, err := s.GetTx(tx, streamCheckpointKind, streamID)
		if err != nil {
			return err
		}
		current := int64(0)
		if raw != nil {
			head, err := Decode[model.StreamCheckpointHead](raw)
			if err != nil {
				return err
			}
			current = head.Seq
		}
		if current != prevSeq {
			return ErrCheckpointMoved
		}
		for _, page := range pages {
			if err := s.PutTx(tx, streamArchiveKind, streamArchiveID(streamID, page.Page), page); err != nil {
				return err
			}
		}
		_, seq, err := ParseStreamOffset(result.NextOffset)
		if err != nil {
			return err
		}
		return s.PutTx(tx, streamCheckpointKind, streamID, model.StreamCheckpointHead{
			StreamID: streamID, Seq: seq, ThroughSeq: throughSeq, Offset: result.NextOffset, UpdatedAt: at,
		})
	})
	if err == nil {
		s.Notify("stream", streamID)
	}
	return result, err
}

// StreamsToCompact lists the open streams under the prefixes that have at least
// backlog messages after their newest checkpoint.
func (s *Store) StreamsToCompact(backlog int64, prefixes ...string) ([]string, error) {
	rows, err := s.reader().Query(s.q(`SELECT id, next_seq FROM durable_streams WHERE closed = 0 AND next_seq > ? AND tenant_id = ? ORDER BY id`), backlog, s.currentTenantID())
	if err != nil {
		return nil, err
	}
	next := map[string]int64{}
	var order []string
	for rows.Next() {
		var id string
		var seq int64
		if err := rows.Scan(&id, &seq); err != nil {
			_ = rows.Close()
			return nil, err
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(id, prefix) {
				next[id], order = seq, append(order, id)
				break
			}
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	var due []string
	for _, id := range order {
		head, err := s.GetStreamCheckpointHead(id)
		if err != nil {
			return nil, err
		}
		if head == nil || next[id]-1-head.Seq >= backlog {
			due = append(due, id)
		}
	}
	return due, nil
}

// streamWatermark returns the first message of a stream that retention has to
// keep: one an active consumer has not acted on, or one after what the newest
// checkpoint covers. ok is false when nothing holds the stream back.
func (s *Store) streamWatermark(streamID string, idleBefore string) (mark int64, ok bool, err error) {
	head, err := s.GetStreamCheckpointHead(streamID)
	if err != nil {
		return 0, false, err
	}
	if head != nil {
		mark, ok = head.ThroughSeq+1, true
	}
	consumers, err := s.StreamConsumers(streamID)
	if err != nil {
		return 0, false, err
	}
	for _, rec := range consumers {
		if !rec.Active || rec.UpdatedAt < idleBefore {
			continue
		}
		if !ok || rec.Seq+1 < mark {
			mark, ok = rec.Seq+1, true
		}
	}
	return mark, ok, nil
}

// retainStreamMessages archives and deletes expired messages below each stream's
// watermark, except board posts, which stay with their case. A consumer that has not committed for the idle time no longer counts.
// Its next read says what it missed.
func (s *Store) retainStreamMessages(cutoff string, policy RetentionPolicy, now time.Time) (ArchiveResult, error) {
	const kind = "stream_messages"
	idle := policy.ConsumerIdleTTL
	if idle <= 0 {
		idle = defaultConsumerIdle
	}
	idleBefore := clock.Format(now.Add(-idle))
	expired := map[string]int64{}
	query, args := s.bindTenant(`SELECT stream_id, MAX(seq) FROM stream_messages WHERE board_seq = 0 AND created_at < ?`, []any{cutoff}, "", true)
	rows, err := s.db.Query(s.q(query+` GROUP BY stream_id`), args...)
	if err != nil {
		return ArchiveResult{}, err
	}
	for rows.Next() {
		var id string
		var last int64
		if err := rows.Scan(&id, &last); err != nil {
			_ = rows.Close()
			return ArchiveResult{}, err
		}
		expired[id] = last
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return ArchiveResult{}, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	enc := json.NewEncoder(gz)
	count, gone := 0, map[string]int64{}
	for id, last := range expired {
		mark, held, err := s.streamWatermark(id, idleBefore)
		if err != nil {
			return ArchiveResult{}, err
		}
		if held {
			last = min(last, mark-1)
		}
		for after := int64(0); after < last; {
			page, err := s.queryStream(`SELECT seq, offset_token, body, created_at FROM stream_messages WHERE stream_id = ? AND seq > ? AND seq <= ? AND created_at < ? AND board_seq = 0 AND tenant_id = ? ORDER BY seq LIMIT 1000`,
				id, id, after, last, cutoff, s.currentTenantID())
			if err != nil {
				return ArchiveResult{}, err
			}
			for _, msg := range page {
				after, gone[id] = msg.Seq, msg.Seq
				if err := enc.Encode(redactArchiveItem(map[string]any{"stream_id": id, "seq": msg.Seq, "offset_token": msg.Offset, "body": msg.Body, "created_at": msg.CreatedAt})); err != nil {
					return ArchiveResult{}, err
				}
				count++
			}
			if len(page) < 1000 {
				break
			}
		}
	}
	if err := gz.Close(); err != nil {
		return ArchiveResult{}, err
	}
	if count == 0 {
		return ArchiveResult{Kind: kind, TenantID: s.currentTenantID()}, nil
	}
	dest, err := writeArchive(policy, s.currentTenantID(), kind, buf.Bytes())
	if err != nil {
		return ArchiveResult{}, err
	}
	err = s.Tx(func(tx *sql.Tx) error {
		for id, last := range gone {
			if _, err := tx.Exec(s.q(`UPDATE durable_streams SET pruned_through = ? WHERE id = ? AND pruned_through < ? AND tenant_id = ?`), last, id, last, s.currentTenantID()); err != nil {
				return err
			}
			if _, err := tx.Exec(s.q(`DELETE FROM stream_messages WHERE stream_id = ? AND seq <= ? AND created_at < ? AND board_seq = 0 AND tenant_id = ?`), id, last, cutoff, s.currentTenantID()); err != nil {
				return err
			}
		}
		_, err := tx.Exec(s.q(`INSERT INTO archive_runs(id, kind, destination, row_count, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)`),
			ids.New("arch"), kind, dest, count, clock.Format(time.Now()), s.currentTenantID())
		return err
	})
	if err != nil {
		return ArchiveResult{}, err
	}
	return ArchiveResult{Kind: kind, TenantID: s.currentTenantID(), Rows: count, Destination: dest}, nil
}
