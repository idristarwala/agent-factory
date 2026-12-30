package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// PutTriageRun stores one tenant-scoped triage cascade run.
func (s *Store) PutTriageRun(rec model.TriageRun) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO triage_runs(id, domain_id, status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body`),
			rec.ID, rec.DomainID, rec.Status, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetTriageRun loads one cascade run in the current tenant.
func (s *Store) GetTriageRun(id string) (*model.TriageRun, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM triage_runs WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.TriageRun](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListTriageRuns lists cascade runs for the current tenant.
func (s *Store) ListTriageRuns(domainID string) ([]model.TriageRun, error) {
	query := `SELECT body FROM triage_runs WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.TriageRun](s, query, args...)
}

// PutIntakeRecord stores one tenant-scoped clarify-first intake record.
func (s *Store) PutIntakeRecord(rec model.IntakeRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO intake_records(id, domain_id, subject_kind, subject_id, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body, updated_at = excluded.updated_at`),
			rec.ID, rec.DomainID, rec.SubjectKind, rec.SubjectID, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt, s.tenantKey())
		return err
	})
}

// GetIntakeRecord loads one intake record in the current tenant.
func (s *Store) GetIntakeRecord(id string) (*model.IntakeRecord, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM intake_records WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.IntakeRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetIntakeForSubject loads the latest intake record for a case or investigation.
func (s *Store) GetIntakeForSubject(kind, subjectID string) (*model.IntakeRecord, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM intake_records WHERE tenant_id = ? AND subject_kind = ? AND subject_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`),
		s.tenantKey(), kind, subjectID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.IntakeRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListIntakeRecords lists intake records for the current tenant.
func (s *Store) ListIntakeRecords(domainID, status string) ([]model.IntakeRecord, error) {
	query := `SELECT body FROM intake_records WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.IntakeRecord](s, query, args...)
}
