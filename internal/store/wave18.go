package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// PutDoneEvaluation stores one tenant-scoped done-criteria evaluation.
func (s *Store) PutDoneEvaluation(rec model.DoneEvaluation) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO done_evaluations(id, domain_id, subject_kind, subject_id, status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body`),
			rec.ID, rec.DomainID, rec.SubjectKind, rec.SubjectID, rec.Status, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetDoneEvaluation loads one evaluation in the current tenant.
func (s *Store) GetDoneEvaluation(id string) (*model.DoneEvaluation, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM done_evaluations WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.DoneEvaluation](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListDoneEvaluations lists evaluations for a subject in the current tenant.
func (s *Store) ListDoneEvaluations(subjectKind, subjectID string) ([]model.DoneEvaluation, error) {
	query := `SELECT body FROM done_evaluations WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if subjectKind != "" {
		query += ` AND subject_kind = ?`
		args = append(args, subjectKind)
	}
	if subjectID != "" {
		query += ` AND subject_id = ?`
		args = append(args, subjectID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.DoneEvaluation](s, query, args...)
}
