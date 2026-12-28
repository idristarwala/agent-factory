package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

// AppendBoardMessage inserts one append-only case board row with a monotonic seq.
func (s *Store) AppendBoardMessage(msg model.CaseBoardMessage) (model.CaseBoardMessage, error) {
	var out model.CaseBoardMessage
	err := s.Tx(func(tx *sql.Tx) error {
		got, err := s.AppendBoardMessageTx(tx, msg)
		if err != nil {
			return err
		}
		out = got
		return nil
	})
	return out, err
}

func (s *Store) AppendBoardMessageTx(tx *sql.Tx, msg model.CaseBoardMessage) (model.CaseBoardMessage, error) {
	if s.dialect == Postgres {
		var locked string
		if err := tx.QueryRow(s.q(`SELECT id FROM records WHERE kind = ? AND id = ? FOR UPDATE`), "case", msg.CaseID).Scan(&locked); err != nil && err != sql.ErrNoRows {
			return model.CaseBoardMessage{}, err
		}
	}
	var next int
	if err := tx.QueryRow(s.q(`SELECT COALESCE(MAX(seq), 0) + 1 FROM case_board_messages WHERE case_id = ?`), msg.CaseID).Scan(&next); err != nil {
		return model.CaseBoardMessage{}, err
	}
	msg.Seq = next
	if msg.Mentions == nil {
		msg.Mentions = []string{}
	}
	if msg.EvidenceRefs == nil {
		msg.EvidenceRefs = []string{}
	}
	mentions, err := canonical.JSON(msg.Mentions)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	refs, err := canonical.JSON(msg.EvidenceRefs)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	usage, err := canonical.JSON(msg.TokenUsage)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	_, err = tx.Exec(s.q(`INSERT INTO case_board_messages(id, case_id, seq, author_id, author_role, mentions, evidence_refs, kind, body, token_usage, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		msg.ID, msg.CaseID, msg.Seq, msg.AuthorID, msg.AuthorRole, string(mentions), string(refs), msg.Kind, msg.Body, string(usage), msg.CreatedAt)
	if err != nil {
		return model.CaseBoardMessage{}, fmt.Errorf("append board message: %w", err)
	}
	return msg, nil
}

func (s *Store) ListBoardMessages(caseID string) ([]model.CaseBoardMessage, error) {
	rows, err := s.reader().Query(s.q(`SELECT id, case_id, seq, author_id, author_role, mentions, evidence_refs, kind, body, token_usage, created_at
		FROM case_board_messages WHERE case_id = ? ORDER BY seq ASC`), caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.CaseBoardMessage{}
	for rows.Next() {
		msg, err := scanBoardMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (s *Store) BoardMessageCount(caseID string) (int, error) {
	var n int
	err := s.reader().QueryRow(s.q(`SELECT COUNT(*) FROM case_board_messages WHERE case_id = ?`), caseID).Scan(&n)
	return n, err
}

type boardScanner interface {
	Scan(dest ...any) error
}

func scanBoardMessage(row boardScanner) (model.CaseBoardMessage, error) {
	var msg model.CaseBoardMessage
	var mentions, refs, usage string
	if err := row.Scan(&msg.ID, &msg.CaseID, &msg.Seq, &msg.AuthorID, &msg.AuthorRole, &mentions, &refs, &msg.Kind, &msg.Body, &usage, &msg.CreatedAt); err != nil {
		return model.CaseBoardMessage{}, err
	}
	_ = json.Unmarshal([]byte(mentions), &msg.Mentions)
	_ = json.Unmarshal([]byte(refs), &msg.EvidenceRefs)
	_ = json.Unmarshal([]byte(usage), &msg.TokenUsage)
	if msg.Mentions == nil {
		msg.Mentions = []string{}
	}
	if msg.EvidenceRefs == nil {
		msg.EvidenceRefs = []string{}
	}
	return msg, nil
}
