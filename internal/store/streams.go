package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
)

const streamOffsetWidth = 20

// FormatStreamOffset returns a lexicographically sortable offset token.
func FormatStreamOffset(seq int64) string {
	if seq < 0 {
		seq = 0
	}
	return fmt.Sprintf("%0*d", streamOffsetWidth, seq)
}

// ParseStreamOffset accepts "-1", "now", or a stored offset token.
func ParseStreamOffset(raw string) (kind string, seq int64, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "-1" {
		return "start", 0, nil
	}
	if raw == "now" {
		return "now", 0, nil
	}
	n, convErr := strconv.ParseInt(raw, 10, 64)
	if convErr != nil || n < 0 {
		return "", 0, fmt.Errorf("invalid offset")
	}
	return "seq", n, nil
}

func (s *Store) streamKey(id string) string {
	return id
}

func (s *Store) scopedID(id string) string {
	return id
}

func (s *Store) recordKey(id string) string {
	return id
}

func (s *Store) GetStream(id string) (*model.DurableStream, error) {
	query, args := s.bindTenant(`SELECT id, content_type, closed, next_seq, created_at, closed_at, pruned_through FROM durable_streams WHERE id = ?`, []any{s.streamKey(id)}, "", true)
	row := s.reader().QueryRow(s.q(query), args...)
	var rec model.DurableStream
	var closed int
	var closedAt sql.NullString
	if err := row.Scan(&rec.ID, &rec.ContentType, &closed, &rec.NextSeq, &rec.CreatedAt, &closedAt, &rec.PrunedThrough); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	rec.Closed = closed != 0
	rec.ClosedAt = closedAt.String
	rec.TailOffset = FormatStreamOffset(rec.NextSeq - 1)
	rec.ID = id
	return &rec, nil
}

func (s *Store) EnsureStream(id, contentType, at string) (*model.DurableStream, bool, error) {
	if contentType == "" {
		contentType = "application/json"
	}
	if at == "" {
		at = clock.Format(clock.Real{}.Now().UTC())
	}
	existing, err := s.GetStream(id)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return existing, false, nil
	}
	err = s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(`INSERT INTO durable_streams(id, content_type, closed, next_seq, created_at, tenant_id) VALUES (?, ?, 0, 1, ?, ?)`), s.streamKey(id), contentType, at, s.currentTenantID())
		return execErr
	})
	if err != nil {
		existing, getErr := s.GetStream(id)
		if getErr == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	created, err := s.GetStream(id)
	return created, true, err
}

func (s *Store) CreateStream(id, contentType, at string, closed bool, body []byte) (*model.DurableStream, bool, error) {
	existing, err := s.GetStream(id)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if existing.ContentType != contentType && contentType != "" {
			return existing, false, fmt.Errorf("content type mismatch")
		}
		if existing.Closed != closed {
			return existing, false, fmt.Errorf("closure status mismatch")
		}
		return existing, false, nil
	}
	if contentType == "" {
		contentType = "application/json"
	}
	rec, _, err := s.EnsureStream(id, contentType, at)
	if err != nil {
		return nil, false, err
	}
	if len(body) > 0 {
		if _, err := s.AppendStream(id, body, model.StreamAppend{}); err != nil {
			return rec, true, err
		}
	}
	if closed {
		if err := s.CloseStream(id, at); err != nil {
			return rec, true, err
		}
	}
	out, err := s.GetStream(id)
	return out, true, err
}

func (s *Store) CloseStream(id, at string) error {
	if at == "" {
		at = clock.Format(clock.Real{}.Now().UTC())
	}
	err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE durable_streams SET closed = 1, closed_at = ? WHERE id = ? AND closed = 0 AND tenant_id = ?`), at, s.streamKey(id), s.currentTenantID())
		return err
	})
	if err == nil {
		s.Notify("stream", id)
	}
	return err
}

// ReopenStream lets a stream take messages again, for a case that goes on.
func (s *Store) ReopenStream(id string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE durable_streams SET closed = 0, closed_at = NULL WHERE id = ? AND closed = 1 AND tenant_id = ?`), s.streamKey(id), s.currentTenantID())
		return err
	})
}

func (s *Store) ListStreamMessages(streamID string, afterSeq int64, limit int) ([]model.StreamMessage, error) {
	if limit <= 0 {
		limit = 1000
	}
	query := `SELECT stream_id, seq, offset_token, body, created_at, producer_id, producer_epoch, producer_seq FROM stream_messages WHERE stream_id = ? AND seq > ? AND tenant_id = ?`
	args := []any{s.streamKey(streamID), afterSeq, s.currentTenantID()}
	query += ` ORDER BY seq LIMIT ?`
	args = append(args, limit)
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.StreamMessage
	for rows.Next() {
		var msg model.StreamMessage
		var producerID sql.NullString
		var epoch, seq sql.NullInt64
		if err := rows.Scan(&msg.StreamID, &msg.Seq, &msg.Offset, &msg.Body, &msg.CreatedAt, &producerID, &epoch, &seq); err != nil {
			return nil, err
		}
		msg.ProducerID = producerID.String
		msg.ProducerEpoch = epoch.Int64
		msg.ProducerSeq = seq.Int64
		msg.StreamID = streamID
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (s *Store) AppendStream(streamID string, body []byte, prod model.StreamAppend) (model.StreamAppendResult, error) {
	if err := s.refuseTopic(streamID, body); err != nil {
		return model.StreamAppendResult{}, err
	}
	var result model.StreamAppendResult
	err := s.Tx(func(tx *sql.Tx) error {
		result = model.StreamAppendResult{}
		return s.appendStreamTx(tx, streamID, body, prod, &result)
	})
	if err == nil && !result.Duplicate {
		s.Notify("stream", streamID)
		s.Notify("token", streamID)
	}
	return result, err
}

func (s *Store) appendStreamTx(tx *sql.Tx, streamID string, body []byte, prod model.StreamAppend, result *model.StreamAppendResult) error {
	var contentType string
	var closed int
	var nextSeq int64
	lock := `SELECT content_type, closed, next_seq FROM durable_streams WHERE id = ? AND tenant_id = ?`
	if s.dialect == Postgres {
		lock += ` FOR UPDATE`
	}
	if err := tx.QueryRow(s.q(lock), s.streamKey(streamID), s.currentTenantID()).Scan(&contentType, &closed, &nextSeq); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("stream not found")
		}
		return err
	}
	result.ContentType = contentType
	result.Closed = closed != 0

	if prod.HasProducer {
		dup, stale, gap, expected, lastSeq, epoch, checkErr := s.checkProducerTx(tx, streamID, prod)
		if checkErr != nil {
			return checkErr
		}
		result.ProducerEpoch = epoch
		result.ProducerSeq = lastSeq
		if stale {
			result.StaleEpoch = true
			return fmt.Errorf("stale producer epoch")
		}
		if gap {
			result.SeqGap = true
			result.ExpectedSeq = expected
			result.ReceivedSeq = prod.Seq
			return fmt.Errorf("producer sequence gap")
		}
		if dup {
			result.Duplicate = true
			result.NextOffset = FormatStreamOffset(nextSeq - 1)
			return nil
		}
	}

	if prod.MessageID != "" {
		var seq int64
		err := tx.QueryRow(s.q(`SELECT seq FROM stream_messages WHERE tenant_id = ? AND stream_id = ? AND message_id = ?`), s.currentTenantID(), s.streamKey(streamID), prod.MessageID).Scan(&seq)
		if err == nil {
			result.Duplicate, result.NextOffset = true, FormatStreamOffset(seq)
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
	}

	if closed != 0 && prod.BoardSeq == 0 {
		if prod.Close && len(body) == 0 {
			result.Closed = true
			result.NextOffset = FormatStreamOffset(nextSeq - 1)
			result.Duplicate = true
			return nil
		}
		return fmt.Errorf("stream closed")
	}

	if len(body) == 0 && !prod.Close {
		return fmt.Errorf("empty body")
	}
	if prod.Tail != nil && *prod.Tail != nextSeq-1 {
		return ErrStreamMoved
	}
	if prod.DeadlineAt != "" {
		at := model.StreamDeadline{ID: prod.DeadlineAt + " " + streamID + " " + FormatStreamOffset(nextSeq), StreamID: streamID, DeadlineAt: prod.DeadlineAt}
		if err := s.PutTx(tx, streamDeadlineKind, at.ID, at); err != nil {
			return err
		}
	}

	if len(body) > 0 {
		offset := FormatStreamOffset(nextSeq)
		at := prod.At
		if at == "" {
			at = clock.Format(clock.Real{}.Now().UTC())
		}
		var producerID any
		var epoch any
		var seq any
		if prod.HasProducer {
			producerID = prod.ProducerID
			epoch = prod.Epoch
			seq = prod.Seq
		}
		if _, err := tx.Exec(s.q(`INSERT INTO stream_messages(stream_id, seq, offset_token, body, created_at, producer_id, producer_epoch, producer_seq, tenant_id, message_id, board_seq) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			s.streamKey(streamID), nextSeq, offset, string(body), at, producerID, epoch, seq, s.currentTenantID(), prod.MessageID, prod.BoardSeq); err != nil {
			return err
		}
		nextSeq++
		if _, err := tx.Exec(s.q(`UPDATE durable_streams SET next_seq = ? WHERE id = ? AND tenant_id = ?`), nextSeq, s.streamKey(streamID), s.currentTenantID()); err != nil {
			return err
		}
	}

	if prod.HasProducer {
		if err := s.upsertProducerTx(tx, streamID, prod); err != nil {
			return err
		}
		result.ProducerEpoch = prod.Epoch
		result.ProducerSeq = prod.Seq
	}

	if prod.Close {
		at := prod.At
		if at == "" {
			at = clock.Format(clock.Real{}.Now().UTC())
		}
		if _, err := tx.Exec(s.q(`UPDATE durable_streams SET closed = 1, closed_at = ? WHERE id = ? AND tenant_id = ?`), at, s.streamKey(streamID), s.currentTenantID()); err != nil {
			return err
		}
		if prod.HasProducer {
			if _, err := tx.Exec(s.q(`UPDATE stream_producers SET closed = 1 WHERE stream_id = ? AND producer_id = ? AND tenant_id = ?`), s.streamKey(streamID), prod.ProducerID, s.currentTenantID()); err != nil {
				return err
			}
		}
		result.Closed = true
	}

	result.NextOffset = FormatStreamOffset(nextSeq - 1)
	return nil
}

func (s *Store) checkProducerTx(tx *sql.Tx, streamID string, prod model.StreamAppend) (dup, stale, gap bool, expected, lastSeq, epoch int64, err error) {
	var storedEpoch, storedSeq int64
	scanErr := tx.QueryRow(s.q(`SELECT epoch, last_seq FROM stream_producers WHERE stream_id = ? AND producer_id = ? AND tenant_id = ?`), s.streamKey(streamID), prod.ProducerID, s.currentTenantID()).Scan(&storedEpoch, &storedSeq)
	if scanErr == sql.ErrNoRows {
		if prod.Seq != 0 {
			return false, false, true, 0, -1, 0, nil
		}
		return false, false, false, 0, -1, prod.Epoch, nil
	}
	if scanErr != nil {
		return false, false, false, 0, 0, 0, scanErr
	}
	if prod.Epoch < storedEpoch {
		return false, true, false, 0, storedSeq, storedEpoch, nil
	}
	if prod.Epoch > storedEpoch {
		if prod.Seq != 0 {
			return false, false, false, 0, storedSeq, storedEpoch, fmt.Errorf("new epoch must start at seq 0")
		}
		return false, false, false, 0, -1, prod.Epoch, nil
	}
	if prod.Seq <= storedSeq {
		return true, false, false, 0, storedSeq, storedEpoch, nil
	}
	if prod.Seq > storedSeq+1 {
		return false, false, true, storedSeq + 1, storedSeq, storedEpoch, nil
	}
	return false, false, false, 0, storedSeq, storedEpoch, nil
}

func (s *Store) upsertProducerTx(tx *sql.Tx, streamID string, prod model.StreamAppend) error {
	_, err := tx.Exec(s.q(`INSERT INTO stream_producers(stream_id, producer_id, epoch, last_seq, last_offset, closed, tenant_id) VALUES (?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(tenant_id, stream_id, producer_id) DO UPDATE SET epoch = excluded.epoch, last_seq = excluded.last_seq, last_offset = excluded.last_offset`),
		s.streamKey(streamID), prod.ProducerID, prod.Epoch, prod.Seq, FormatStreamOffset(prod.Seq), s.currentTenantID())
	return err
}

func EncodeStreamJSON(v any) ([]byte, error) {
	return json.Marshal(v)
}
