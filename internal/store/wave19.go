package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// PutReplicationGate stores one tenant-scoped worst-of-N record.
func (s *Store) PutReplicationGate(rec model.ReplicationGate) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	status := "failed"
	if rec.Passed {
		status = "passed"
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO replication_gates(id, domain_id, subject_kind, subject_id, status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body`),
			rec.ID, rec.DomainID, rec.SubjectKind, rec.SubjectID, status, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetReplicationGate loads one replication gate in the current tenant.
func (s *Store) GetReplicationGate(id string) (*model.ReplicationGate, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM replication_gates WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.ReplicationGate](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListReplicationGates lists gates for a subject in the current tenant.
func (s *Store) ListReplicationGates(subjectKind, subjectID string) ([]model.ReplicationGate, error) {
	query := `SELECT body FROM replication_gates WHERE tenant_id = ?`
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
	return listJSON[model.ReplicationGate](s, query, args...)
}

// PutEvaluatorLock stores one tenant-scoped evaluator manifest.
func (s *Store) PutEvaluatorLock(rec model.EvaluatorLock) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO evaluator_locks(id, run_kind, run_id, hash, status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET hash = excluded.hash, status = excluded.status, body = excluded.body`),
			rec.ID, rec.RunKind, rec.RunID, rec.Hash, rec.Status, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetEvaluatorLock loads one evaluator lock in the current tenant.
func (s *Store) GetEvaluatorLock(id string) (*model.EvaluatorLock, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM evaluator_locks WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.EvaluatorLock](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetEvaluatorLockByRun loads the latest lock for a run.
func (s *Store) GetEvaluatorLockByRun(runKind, runID string) (*model.EvaluatorLock, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM evaluator_locks WHERE run_kind = ? AND run_id = ? AND tenant_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`),
		runKind, runID, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.EvaluatorLock](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListEvaluatorLocks lists evaluator locks in the current tenant.
func (s *Store) ListEvaluatorLocks(runKind string) ([]model.EvaluatorLock, error) {
	query := `SELECT body FROM evaluator_locks WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if runKind != "" {
		query += ` AND run_kind = ?`
		args = append(args, runKind)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.EvaluatorLock](s, query, args...)
}
