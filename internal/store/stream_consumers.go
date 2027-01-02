package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const streamConsumerKind = "stream_consumer"

func streamConsumerRecordID(streamID, consumerID string) string {
	return streamID + "::" + consumerID
}

// CommitStreamConsumerOffset durably records the highest sequence number a
// consumer has acted on for a stream within the current tenant. Commits are
// monotonic unless ResetStreamConsumerOffset is called explicitly.
func (s *Store) CommitStreamConsumerOffset(streamID, consumerID string, seq int64, at string) (model.StreamConsumerOffset, error) {
	streamID = strings.TrimSpace(streamID)
	consumerID = strings.TrimSpace(consumerID)
	if streamID == "" || consumerID == "" {
		return model.StreamConsumerOffset{}, fmt.Errorf("stream_id and consumer_id are required")
	}
	if seq < 0 {
		seq = 0
	}
	if at == "" {
		at = clock.Format(clock.Real{}.Now().UTC())
	}
	id := streamConsumerRecordID(streamID, consumerID)
	var out model.StreamConsumerOffset
	err := s.Tx(func(tx *sql.Tx) error {
		curSeq := int64(0)
		if raw, err := s.GetTxForUpdate(tx, streamConsumerKind, id); err != nil {
			return err
		} else if raw != nil {
			existing, decErr := Decode[model.StreamConsumerOffset](raw)
			if decErr == nil && existing.Seq > curSeq {
				curSeq = existing.Seq
			}
		}
		if seq < curSeq {
			seq = curSeq
		}
		out = model.StreamConsumerOffset{
			ID:         id,
			TenantID:   s.currentTenantID(),
			StreamID:   streamID,
			ConsumerID: consumerID,
			Seq:        seq,
			Offset:     FormatStreamOffset(seq),
			Active:     true,
			UpdatedAt:  at,
		}
		return s.PutTx(tx, streamConsumerKind, id, out)
	})
	return out, err
}

// GetStreamConsumerOffset returns the committed offset for (tenant, stream, consumer),
// or nil if the consumer has never committed or was reset.
func (s *Store) GetStreamConsumerOffset(streamID, consumerID string) (*model.StreamConsumerOffset, error) {
	id := streamConsumerRecordID(strings.TrimSpace(streamID), strings.TrimSpace(consumerID))
	raw, err := s.Get(streamConsumerKind, id)
	if err != nil || raw == nil {
		return nil, err
	}
	rec, err := Decode[model.StreamConsumerOffset](raw)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ResetStreamConsumerOffset clears a consumer's committed offset so its next
// read starts from the latest checkpoint (or beginning if none exists).
func (s *Store) ResetStreamConsumerOffset(streamID, consumerID string) error {
	id := streamConsumerRecordID(strings.TrimSpace(streamID), strings.TrimSpace(consumerID))
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM records WHERE kind = ? AND id = ? AND COALESCE(tenant_id, '') = ?`),
			streamConsumerKind, id, s.currentTenantID())
		return err
	})
}

// MinActiveConsumerSeq returns the lowest committed sequence number among
// active consumers on streamID for the current tenant.
func (s *Store) MinActiveConsumerSeq(streamID string) (int64, bool, error) {
	rows, err := s.Find(streamConsumerKind, "stream_id", streamID)
	if err != nil {
		return 0, false, err
	}
	var minSeq int64
	found := false
	for _, raw := range rows {
		rec, err := Decode[model.StreamConsumerOffset](raw)
		if err != nil || !rec.Active {
			continue
		}
		if !found || rec.Seq < minSeq {
			minSeq = rec.Seq
			found = true
		}
	}
	return minSeq, found, nil
}

// EarliestStreamSeq returns the minimum retained sequence number in
// stream_messages for (tenant, streamID).
func (s *Store) EarliestStreamSeq(streamID string) (int64, bool, error) {
	var minSeq sql.NullInt64
	err := s.reader().QueryRow(
		s.q(`SELECT MIN(seq) FROM stream_messages WHERE stream_id = ? AND COALESCE(tenant_id, '') = ?`),
		s.streamKey(streamID), s.currentTenantID(),
	).Scan(&minSeq)
	if err != nil {
		return 0, false, err
	}
	if !minSeq.Valid {
		return 0, false, nil
	}
	return minSeq.Int64, true, nil
}

// ListStreamMessagesAsOf lists messages on streamID with seq > afterSeq and,
// when asOf is non-empty, created_at <= asOf (preventing future leakage in backtests).
func (s *Store) ListStreamMessagesAsOf(streamID string, afterSeq int64, asOf string, limit int) ([]model.StreamMessage, error) {
	if strings.TrimSpace(asOf) == "" {
		return s.ListStreamMessages(streamID, afterSeq, limit)
	}
	if limit <= 0 {
		limit = 1000
	}
	query := `SELECT stream_id, seq, offset_token, body, created_at, producer_id, producer_epoch, producer_seq FROM stream_messages WHERE stream_id = ? AND seq > ? AND created_at <= ? AND COALESCE(tenant_id, '') = ? ORDER BY seq LIMIT ?`
	args := []any{s.streamKey(streamID), afterSeq, asOf, s.currentTenantID(), limit}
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

// latestCheckpointSeq returns the highest sequence number of a checkpoint
// message on streamID for the current tenant, if any.
func (s *Store) latestCheckpointSeq(streamID string) (int64, bool, error) {
	rows, err := s.reader().Query(
		s.q(`SELECT seq, body FROM stream_messages WHERE stream_id = ? AND COALESCE(tenant_id, '') = ? ORDER BY seq DESC`),
		s.streamKey(streamID), s.currentTenantID(),
	)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var body string
		if err := rows.Scan(&seq, &body); err != nil {
			return 0, false, err
		}
		if strings.Contains(body, `"kind":"checkpoint"`) || strings.Contains(body, `"kind": "checkpoint"`) {
			return seq, true, nil
		}
	}
	return 0, false, rows.Err()
}

// streamLowWatermarks returns, for every stream of the current tenant that has
// active consumers or a checkpoint, the lowest sequence number that must NOT be
// deleted by retention (i.e. retention may only delete seq < watermark).
func (s *Store) streamLowWatermarks() (map[string]int64, error) {
	rows, err := s.reader().Query(
		s.q(`SELECT DISTINCT stream_id FROM stream_messages WHERE COALESCE(tenant_id, '') = ?`),
		s.currentTenantID(),
	)
	if err != nil {
		return nil, err
	}
	var streamIDs []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			_ = rows.Close()
			return nil, err
		}
		streamIDs = append(streamIDs, sid)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	marks := map[string]int64{}
	for _, sid := range streamIDs {
		minConsumer, hasConsumer, err := s.MinActiveConsumerSeq(sid)
		if err != nil {
			return nil, err
		}
		cpSeq, hasCP, err := s.latestCheckpointSeq(sid)
		if err != nil {
			return nil, err
		}
		switch {
		case hasConsumer && hasCP:
			// Protect both unread consumer messages (seq > minConsumer) and the
			// latest checkpoint (seq == cpSeq): only seq < min(minConsumer+1, cpSeq)
			// is safe to delete.
			wm := minConsumer + 1
			if cpSeq < wm {
				wm = cpSeq
			}
			marks[sid] = wm
		case hasConsumer:
			// Protect unread messages (seq > minConsumer); committed messages
			// <= minConsumer may be pruned once expired.
			marks[sid] = minConsumer + 1
		case hasCP:
			// Keep the latest checkpoint itself (seq == cpSeq) and anything after it.
			marks[sid] = cpSeq
		}
	}
	return marks, nil
}

// retainStreamMessages archives and deletes expired stream_messages rows only
// below each stream's low watermark (the minimum of active consumers' committed
// offsets and the latest checkpoint sequence). Streams with no active consumers
// and no checkpoint expire purely by created_at.
func (s *Store) retainStreamMessages(cutoff string, policy RetentionPolicy) (ArchiveResult, error) {
	marks, err := s.streamLowWatermarks()
	if err != nil {
		return ArchiveResult{Kind: "stream_messages"}, err
	}
	query, args := s.bindTenant(`SELECT stream_id, seq, offset_token, body, created_at FROM stream_messages WHERE created_at < ?`, []any{cutoff}, "", true)
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return ArchiveResult{Kind: "stream_messages"}, err
	}
	type deleteKey struct {
		streamID string
		seq      int64
	}
	var toDelete []deleteKey
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	enc := json.NewEncoder(gz)
	for rows.Next() {
		var streamID, offset, body, created string
		var seq int64
		if err := rows.Scan(&streamID, &seq, &offset, &body, &created); err != nil {
			_ = rows.Close()
			_ = gz.Close()
			return ArchiveResult{Kind: "stream_messages"}, err
		}
		if wm, protected := marks[streamID]; protected && seq >= wm {
			continue
		}
		item := redact.Value(map[string]any{
			"stream_id":    streamID,
			"seq":          seq,
			"offset_token": offset,
			"body":         body,
			"created_at":   created,
		})
		if err := enc.Encode(item); err != nil {
			_ = rows.Close()
			_ = gz.Close()
			return ArchiveResult{Kind: "stream_messages"}, err
		}
		toDelete = append(toDelete, deleteKey{streamID: streamID, seq: seq})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = gz.Close()
		return ArchiveResult{Kind: "stream_messages"}, err
	}
	_ = rows.Close()
	if err := gz.Close(); err != nil {
		return ArchiveResult{Kind: "stream_messages"}, err
	}
	if len(toDelete) == 0 {
		return ArchiveResult{Kind: "stream_messages"}, nil
	}
	name := fmt.Sprintf("stream_messages-%s.jsonl.gz", time.Now().UTC().Format("20060102T150405.000000000Z"))
	dest, err := writeArchive(policy, name, buf.Bytes())
	if err != nil {
		return ArchiveResult{Kind: "stream_messages"}, err
	}
	err = s.Tx(func(tx *sql.Tx) error {
		for _, k := range toDelete {
			delQ, delArgs := s.bindTenant(`DELETE FROM stream_messages WHERE stream_id = ? AND seq = ?`, []any{k.streamID, k.seq}, "", true)
			if _, execErr := tx.Exec(s.q(delQ), delArgs...); execErr != nil {
				return execErr
			}
		}
		return nil
	})
	if err != nil {
		return ArchiveResult{Kind: "stream_messages", Destination: dest}, err
	}
	return ArchiveResult{Kind: "stream_messages", Rows: len(toDelete), Destination: dest}, nil
}
