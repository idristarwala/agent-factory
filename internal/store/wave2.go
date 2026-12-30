package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

func (s *Store) PutEvalRun(run model.EvalRun) error {
	raw, err := canonical.JSON(run)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO eval_runs(id, domain_id, mode, cases_path, body, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET body = excluded.body`),
			run.ID, run.DomainID, run.Mode, emptyToNil(run.CasesPath), string(raw), run.CreatedAt, s.currentTenantID())
		return err
	})
}

func (s *Store) ListEvalRuns(domainID string) ([]model.EvalRun, error) {
	query := `SELECT body FROM eval_runs`
	args := []any{}
	if domainID != "" {
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	}
	if tenant := s.currentTenantID(); tenant != "" {
		if len(args) == 0 {
			query += ` WHERE tenant_id = ?`
		} else {
			query += ` AND tenant_id = ?`
		}
		args = append(args, tenant)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.EvalRun{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var run model.EvalRun
		if err := json.Unmarshal([]byte(body), &run); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (s *Store) GetEvalRun(id string) (*model.EvalRun, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM eval_runs WHERE id = ?`), id).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var run model.EvalRun
	if err := json.Unmarshal([]byte(body), &run); err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Store) PutTrigger(tr model.InboundTrigger) error {
	raw, err := canonical.JSON(tr)
	if err != nil {
		return err
	}
	enabled := 0
	if tr.Enabled {
		enabled = 1
	}
	sealed, err := secrets.SealAAD(tr.Secret, "inbound_triggers:"+tr.ID+":secret")
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO inbound_triggers(id, domain_id, kind, enabled, spec, secret, last_run_at, next_run_at, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET
				domain_id = excluded.domain_id,
				kind = excluded.kind,
				enabled = excluded.enabled,
				spec = excluded.spec,
				secret = excluded.secret,
				last_run_at = excluded.last_run_at,
				next_run_at = excluded.next_run_at,
				updated_at = excluded.updated_at`),
			tr.ID, tr.DomainID, tr.Kind, enabled, string(raw), emptyToNil(sealed),
			emptyToNil(tr.LastRunAt), emptyToNil(tr.NextRunAt), tr.CreatedAt, tr.UpdatedAt, s.currentTenantID())
		return err
	})
}

func (s *Store) GetTrigger(id string) (*model.InboundTrigger, error) {
	var spec, secret sql.NullString
	var last, next sql.NullString
	var enabled int
	var tr model.InboundTrigger
	err := s.reader().QueryRow(s.q(`SELECT id, domain_id, kind, enabled, spec, secret, last_run_at, next_run_at, created_at, updated_at
		FROM inbound_triggers WHERE id = ? AND COALESCE(tenant_id, '') = ?`), id, s.currentTenantID()).Scan(
		&tr.ID, &tr.DomainID, &tr.Kind, &enabled, &spec, &secret, &last, &next, &tr.CreatedAt, &tr.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if spec.Valid && spec.String != "" {
		_ = json.Unmarshal([]byte(spec.String), &tr)
	}
	tr.Enabled = enabled == 1
	if secret.Valid {
		opened, openErr := secrets.OpenAAD(secret.String, "inbound_triggers:"+id+":secret")
		if openErr != nil {
			return nil, openErr
		}
		tr.Secret = opened
		tr.HasSecret = opened != ""
		if opened != "" && secrets.MasterKey() != nil && !secrets.IsSealed(secret.String) {
			_ = s.PutTrigger(tr)
		}
	}
	if last.Valid {
		tr.LastRunAt = last.String
	}
	if next.Valid {
		tr.NextRunAt = next.String
	}
	return &tr, nil
}

func (s *Store) ListTriggers(domainID string) ([]model.InboundTrigger, error) {
	query := `SELECT id FROM inbound_triggers`
	args := []any{}
	if domainID != "" {
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	}
	if tenant := s.currentTenantID(); tenant != "" {
		if len(args) == 0 {
			query += ` WHERE tenant_id = ?`
		} else {
			query += ` AND tenant_id = ?`
		}
		args = append(args, tenant)
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	out := []model.InboundTrigger{}
	for _, id := range ids {
		tr, err := s.GetTrigger(id)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			out = append(out, *tr)
		}
	}
	return out, nil
}

func (s *Store) ListDueScheduleTriggers(now string) ([]model.InboundTrigger, error) {
	rows, err := s.reader().Query(s.q(`SELECT id FROM inbound_triggers WHERE kind = ? AND enabled = 1 AND (next_run_at IS NULL OR next_run_at <= ?) ORDER BY next_run_at, id`), "schedule", now)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	out := []model.InboundTrigger{}
	for _, id := range ids {
		tr, err := s.GetTrigger(id)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			out = append(out, *tr)
		}
	}
	return out, nil
}

func (s *Store) PutTriggerRun(run model.TriggerRun) (model.TriggerRun, bool, error) {
	var existing model.TriggerRun
	inserted := false
	err := s.Tx(func(tx *sql.Tx) error {
		var id, triggerID, domainID, key, caseID, status, detail, created string
		err := tx.QueryRow(s.q(`SELECT id, trigger_id, domain_id, idempotency_key, COALESCE(case_id, ''), status, COALESCE(detail, ''), created_at
			FROM trigger_runs WHERE trigger_id = ? AND idempotency_key = ? AND COALESCE(tenant_id, '') = ?`), run.TriggerID, run.IdempotencyKey, s.currentTenantID()).
			Scan(&id, &triggerID, &domainID, &key, &caseID, &status, &detail, &created)
		if err == nil {
			existing = model.TriggerRun{ID: id, TriggerID: triggerID, DomainID: domainID, IdempotencyKey: key, CaseID: caseID, Status: status, Detail: detail, CreatedAt: created}
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
		_, err = tx.Exec(s.q(`INSERT INTO trigger_runs(id, trigger_id, domain_id, idempotency_key, case_id, status, detail, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			run.ID, run.TriggerID, run.DomainID, run.IdempotencyKey, emptyToNil(run.CaseID), run.Status, emptyToNil(run.Detail), run.CreatedAt, s.currentTenantID())
		if err != nil {
			return err
		}
		existing = run
		inserted = true
		return nil
	})
	return existing, inserted, err
}

func (s *Store) UpdateTriggerRun(run model.TriggerRun) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE trigger_runs SET case_id = ?, status = ?, detail = ? WHERE id = ?`),
			emptyToNil(run.CaseID), run.Status, emptyToNil(run.Detail), run.ID)
		return err
	})
}

func (s *Store) ListTriggerRuns(domainID, triggerID string, limit int) ([]model.TriggerRun, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT id, trigger_id, domain_id, idempotency_key, COALESCE(case_id, ''), status, COALESCE(detail, ''), created_at FROM trigger_runs WHERE COALESCE(tenant_id, '') = ?`
	args := []any{s.currentTenantID()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if triggerID != "" {
		query += ` AND trigger_id = ?`
		args = append(args, triggerID)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.TriggerRun{}
	for rows.Next() {
		var run model.TriggerRun
		if err := rows.Scan(&run.ID, &run.TriggerID, &run.DomainID, &run.IdempotencyKey, &run.CaseID, &run.Status, &run.Detail, &run.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (s *Store) ClaimScheduleFire(triggerID, windowKey, now string) (bool, error) {
	claimed := false
	err := s.Tx(func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRow(s.q(`SELECT id FROM trigger_runs WHERE trigger_id = ? AND idempotency_key = ? AND COALESCE(tenant_id, '') = ?`), triggerID, windowKey, s.currentTenantID()).Scan(&existing)
		if err == nil {
			claimed = false
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
		_, err = tx.Exec(s.q(`UPDATE inbound_triggers SET last_run_at = ?, updated_at = ? WHERE id = ? AND enabled = 1 AND COALESCE(tenant_id, '') = ?`), now, now, triggerID, s.currentTenantID())
		if err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func triggerStoreError(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}
