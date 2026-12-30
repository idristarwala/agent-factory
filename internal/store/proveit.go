package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// ProveItRun is a persisted baseline, holdout, FDR, or release-gate result.
type ProveItRun struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	DomainID  string         `json:"domain_id,omitempty"`
	Status    string         `json:"status"`
	Body      map[string]any `json:"body"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	TenantID  string         `json:"tenant_id,omitempty"`
}

// SealedHoldoutAccess logs one sealed-split read.
type SealedHoldoutAccess struct {
	ID        string         `json:"id"`
	DomainID  string         `json:"domain_id"`
	SplitID   string         `json:"split_id"`
	ActorID   string         `json:"actor_id"`
	Purpose   string         `json:"purpose"`
	Body      map[string]any `json:"body,omitempty"`
	CreatedAt string         `json:"created_at"`
	TenantID  string         `json:"tenant_id,omitempty"`
}

// ReleaseFreeze records the frozen configuration for a release evaluation.
type ReleaseFreeze struct {
	ID         string         `json:"id"`
	ReleaseID  string         `json:"release_id"`
	ConfigHash string         `json:"config_hash"`
	Status     string         `json:"status"`
	Body       map[string]any `json:"body"`
	CreatedAt  string         `json:"created_at"`
	UpdatedAt  string         `json:"updated_at"`
	TenantID   string         `json:"tenant_id,omitempty"`
}

// PutProveItRun inserts or replaces a Prove It run.
func (s *Store) PutProveItRun(run ProveItRun) error {
	raw, err := json.Marshal(run.Body)
	if err != nil {
		return err
	}
	tenant := s.tenantKey()
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO proveit_runs(id, kind, domain_id, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET kind = excluded.kind, domain_id = excluded.domain_id, status = excluded.status,
			body = excluded.body, updated_at = excluded.updated_at`),
			run.ID, run.Kind, run.DomainID, run.Status, string(raw), run.CreatedAt, run.UpdatedAt, tenant)
		return err
	})
}

// GetProveItRun loads one run in the current tenant.
func (s *Store) GetProveItRun(id string) (*ProveItRun, error) {
	query := `SELECT id, kind, domain_id, status, body, created_at, updated_at, tenant_id FROM proveit_runs WHERE id = ?`
	args := []any{id}
	if tenant := s.tenantKey(); tenant != "" {
		query += ` AND tenant_id = ?`
		args = append(args, tenant)
	}
	var run ProveItRun
	var body string
	err := s.reader().QueryRow(s.q(query), args...).Scan(&run.ID, &run.Kind, &run.DomainID, &run.Status, &body, &run.CreatedAt, &run.UpdatedAt, &run.TenantID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(body), &run.Body); err != nil {
		return nil, err
	}
	return &run, nil
}

// ListProveItRuns returns runs of one kind, newest first.
func (s *Store) ListProveItRuns(kind string) ([]ProveItRun, error) {
	query := `SELECT id, kind, domain_id, status, body, created_at, updated_at, tenant_id FROM proveit_runs`
	args := []any{}
	where := []string{}
	if kind != "" {
		where = append(where, `kind = ?`)
		args = append(args, kind)
	}
	if tenant := s.tenantKey(); tenant != "" {
		where = append(where, `tenant_id = ?`)
		args = append(args, tenant)
	}
	if len(where) > 0 {
		query += ` WHERE ` + where[0]
		for i := 1; i < len(where); i++ {
			query += ` AND ` + where[i]
		}
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProveItRun{}
	for rows.Next() {
		var run ProveItRun
		var body string
		if err := rows.Scan(&run.ID, &run.Kind, &run.DomainID, &run.Status, &body, &run.CreatedAt, &run.UpdatedAt, &run.TenantID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &run.Body); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// PutSealedHoldoutAccess appends one sealed-split access log row.
func (s *Store) PutSealedHoldoutAccess(row SealedHoldoutAccess) error {
	raw, err := json.Marshal(row.Body)
	if err != nil {
		return err
	}
	if row.Body == nil {
		raw = []byte("{}")
	}
	tenant := s.tenantKey()
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO sealed_holdout_access(id, domain_id, split_id, actor_id, purpose, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
			row.ID, row.DomainID, row.SplitID, row.ActorID, row.Purpose, string(raw), row.CreatedAt, tenant)
		return err
	})
}

// ListSealedHoldoutAccess returns access logs for a domain.
func (s *Store) ListSealedHoldoutAccess(domainID string) ([]SealedHoldoutAccess, error) {
	query := `SELECT id, domain_id, split_id, actor_id, purpose, body, created_at, tenant_id FROM sealed_holdout_access`
	args := []any{}
	where := []string{}
	if domainID != "" {
		where = append(where, `domain_id = ?`)
		args = append(args, domainID)
	}
	if tenant := s.tenantKey(); tenant != "" {
		where = append(where, `tenant_id = ?`)
		args = append(args, tenant)
	}
	if len(where) > 0 {
		query += ` WHERE ` + where[0]
		for i := 1; i < len(where); i++ {
			query += ` AND ` + where[i]
		}
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SealedHoldoutAccess{}
	for rows.Next() {
		var row SealedHoldoutAccess
		var body string
		if err := rows.Scan(&row.ID, &row.DomainID, &row.SplitID, &row.ActorID, &row.Purpose, &body, &row.CreatedAt, &row.TenantID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(body), &row.Body)
		out = append(out, row)
	}
	return out, rows.Err()
}

// PutReleaseFreeze stores the frozen configuration for a release.
func (s *Store) PutReleaseFreeze(row ReleaseFreeze) error {
	raw, err := json.Marshal(row.Body)
	if err != nil {
		return err
	}
	tenant := s.tenantKey()
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO release_freezes(id, release_id, config_hash, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET config_hash = excluded.config_hash, status = excluded.status,
			body = excluded.body, updated_at = excluded.updated_at`),
			row.ID, row.ReleaseID, row.ConfigHash, row.Status, string(raw), row.CreatedAt, row.UpdatedAt, tenant)
		return err
	})
}

// GetReleaseFreeze loads the freeze for a release id.
func (s *Store) GetReleaseFreeze(releaseID string) (*ReleaseFreeze, error) {
	query := `SELECT id, release_id, config_hash, status, body, created_at, updated_at, tenant_id FROM release_freezes WHERE release_id = ?`
	args := []any{releaseID}
	if tenant := s.tenantKey(); tenant != "" {
		query += ` AND tenant_id = ?`
		args = append(args, tenant)
	}
	var row ReleaseFreeze
	var body string
	err := s.reader().QueryRow(s.q(query), args...).Scan(&row.ID, &row.ReleaseID, &row.ConfigHash, &row.Status, &body, &row.CreatedAt, &row.UpdatedAt, &row.TenantID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(body), &row.Body); err != nil {
		return nil, err
	}
	return &row, nil
}

// ListReleaseFreezes returns freeze records newest first.
func (s *Store) ListReleaseFreezes() ([]ReleaseFreeze, error) {
	query := `SELECT id, release_id, config_hash, status, body, created_at, updated_at, tenant_id FROM release_freezes`
	args := []any{}
	if tenant := s.tenantKey(); tenant != "" {
		query += ` WHERE tenant_id = ?`
		args = append(args, tenant)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseFreeze{}
	for rows.Next() {
		var row ReleaseFreeze
		var body string
		if err := rows.Scan(&row.ID, &row.ReleaseID, &row.ConfigHash, &row.Status, &body, &row.CreatedAt, &row.UpdatedAt, &row.TenantID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &row.Body); err != nil {
			return nil, fmt.Errorf("release freeze: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
