package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// PutBusinessValueRun stores one tenant-scoped scoring report.
func (s *Store) PutBusinessValueRun(rec model.BusinessValueRun) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO business_value_runs(id, dataset_id, method, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET body = excluded.body, dataset_id = excluded.dataset_id, method = excluded.method`),
			rec.ID, rec.DatasetID, rec.Method, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetBusinessValueRun loads one scoring report in the current tenant.
func (s *Store) GetBusinessValueRun(id string) (*model.BusinessValueRun, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM business_value_runs WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.BusinessValueRun](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListBusinessValueRuns lists scoring reports for the current tenant.
func (s *Store) ListBusinessValueRuns(datasetID string) ([]model.BusinessValueRun, error) {
	query := `SELECT body FROM business_value_runs WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if datasetID != "" {
		query += ` AND dataset_id = ?`
		args = append(args, datasetID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.BusinessValueRun](s, query, args...)
}

// PutPublicSubmission stores one local or externally recorded submission.
func (s *Store) PutPublicSubmission(rec model.PublicSubmission) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO public_submissions(id, benchmark, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body, updated_at = excluded.updated_at`),
			rec.ID, rec.Benchmark, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt, s.tenantKey())
		return err
	})
}

// GetPublicSubmission loads one submission in the current tenant.
func (s *Store) GetPublicSubmission(id string) (*model.PublicSubmission, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM public_submissions WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.PublicSubmission](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListPublicSubmissions lists submissions for the current tenant.
func (s *Store) ListPublicSubmissions(benchmark string) ([]model.PublicSubmission, error) {
	query := `SELECT body FROM public_submissions WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if benchmark != "" {
		query += ` AND benchmark = ?`
		args = append(args, benchmark)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.PublicSubmission](s, query, args...)
}

// PutChallengePack stores one intake record.
func (s *Store) PutChallengePack(rec model.ChallengePackRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO challenge_packs(id, name, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, body = excluded.body, updated_at = excluded.updated_at`),
			rec.ID, rec.Name, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt, s.tenantKey())
		return err
	})
}

// GetChallengePack loads one challenge pack in the current tenant.
func (s *Store) GetChallengePack(id string) (*model.ChallengePackRecord, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM challenge_packs WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.ChallengePackRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListChallengePacks lists challenge packs for the current tenant.
func (s *Store) ListChallengePacks() ([]model.ChallengePackRecord, error) {
	return listJSON[model.ChallengePackRecord](s, `SELECT body FROM challenge_packs WHERE tenant_id = ? ORDER BY created_at, id`, s.tenantKey())
}

func listJSON[T any](s *Store, query string, args ...any) ([]T, error) {
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[T](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
