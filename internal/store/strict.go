package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Store) PutGovernance(key, value string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO governance_state(key, value, tenant_id) VALUES (?, ?, ?)
			ON CONFLICT(tenant_id, key) DO UPDATE SET value = excluded.value`), key, value, s.currentTenantID())
		return err
	})
}

func (s *Store) GetGovernance(key string) (string, error) {
	var value string
	err := s.retryBusy(func() error {
		value = ""
		query, args := s.bindTenant(`SELECT value FROM governance_state WHERE key = ?`, []any{key}, "", true)
		scanErr := s.reader().QueryRow(s.q(query), args...).Scan(&value)
		if scanErr == sql.ErrNoRows {
			return nil
		}
		return scanErr
	})
	return value, err
}

func (s *Store) EnsureBudget(tx *sql.Tx, domainID string, limit float64) error {
	_, err := tx.Exec(s.q(`INSERT INTO budget(domain_id, spent_limit, reserved, committed, tenant_id) VALUES (?, ?, 0, 0, ?)
		ON CONFLICT(tenant_id, domain_id) DO UPDATE SET spent_limit = excluded.spent_limit`), domainID, limit, s.currentTenantID())
	return err
}

func (s *Store) UpdateBudgetLimit(domainID string, limit float64) error {
	return s.Tx(func(tx *sql.Tx) error {
		return s.EnsureBudget(tx, domainID, limit)
	})
}

func (s *Store) ReserveBudget(domainID string, amount float64, limit float64) (string, error) {
	id := ids.New("rsv")
	over := false
	err := s.Tx(func(tx *sql.Tx) error {
		if err := s.EnsureBudget(tx, domainID, limit); err != nil {
			return err
		}
		var spentLimit, reserved, committed float64
		lock := `SELECT spent_limit, reserved, committed FROM budget WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`
		args := []any{domainID, s.currentTenantID()}
		if s.dialect == Postgres {
			lock += ` FOR UPDATE`
		}
		if err := tx.QueryRow(s.q(lock), args...).Scan(&spentLimit, &reserved, &committed); err != nil {
			return err
		}
		if reserved+committed+amount > spentLimit+1e-12 {
			over = true
			return nil
		}
		if _, err := tx.Exec(s.q(`UPDATE budget SET reserved = reserved + ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), amount, domainID, s.currentTenantID()); err != nil {
			return err
		}
		_, err := tx.Exec(s.q(`INSERT INTO reservations(id, domain_id, amount, status, tenant_id) VALUES (?, ?, ?, ?, ?)`), id, domainID, amount, "reserved", s.currentTenantID())
		return err
	})
	if err != nil {
		return "", err
	}
	if over {
		return "", fmt.Errorf("committed spending would exceed the domain limit")
	}
	return id, nil
}

// RecordSpending commits money that is already spent. Unlike a reservation it is
// never refused, because leaving it out would hide it.
func (s *Store) RecordSpending(domainID string, amount, limit float64) error {
	if amount <= 0 {
		return nil
	}
	return s.Tx(func(tx *sql.Tx) error {
		if err := s.EnsureBudget(tx, domainID, limit); err != nil {
			return err
		}
		_, err := tx.Exec(s.q(`UPDATE budget SET committed = committed + ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), amount, domainID, s.currentTenantID())
		return err
	})
}

func (s *Store) SettleBudget(reservationID string, actual *float64) error {
	return s.Tx(func(tx *sql.Tx) error {
		var domainID, status string
		var amount float64
		lock := `SELECT domain_id, amount, status FROM reservations WHERE id = ? AND COALESCE(tenant_id, '') = ?`
		if s.dialect == Postgres {
			lock += ` FOR UPDATE`
		}
		err := tx.QueryRow(s.q(lock), reservationID, s.currentTenantID()).Scan(&domainID, &amount, &status)
		if err == sql.ErrNoRows {
			return fmt.Errorf("reservation %s is not reserved", reservationID)
		}
		if err != nil {
			return err
		}
		res, err := tx.Exec(s.q(`UPDATE reservations SET status = ? WHERE id = ? AND status = 'reserved' AND COALESCE(tenant_id, '') = ?`), "settled", reservationID, s.currentTenantID())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("reservation %s is not reserved", reservationID)
		}
		spent := amount
		if actual != nil {
			spent = *actual
			if spent < 0 {
				spent = 0
			}
		}
		_, err = tx.Exec(s.q(`UPDATE budget SET reserved = reserved - ?, committed = committed + ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), amount, spent, domainID, s.currentTenantID())
		return err
	})
}

func (s *Store) ReleaseBudget(reservationID string) error {
	return s.Tx(func(tx *sql.Tx) error {
		var domainID, status string
		var amount float64
		lock := `SELECT domain_id, amount, status FROM reservations WHERE id = ? AND COALESCE(tenant_id, '') = ?`
		if s.dialect == Postgres {
			lock += ` FOR UPDATE`
		}
		err := tx.QueryRow(s.q(lock), reservationID, s.currentTenantID()).Scan(&domainID, &amount, &status)
		if err == sql.ErrNoRows {
			return fmt.Errorf("reservation %s is not reserved", reservationID)
		}
		if err != nil {
			return err
		}
		res, err := tx.Exec(s.q(`UPDATE reservations SET status = ? WHERE id = ? AND status = 'reserved' AND COALESCE(tenant_id, '') = ?`), "released", reservationID, s.currentTenantID())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("reservation %s is not reserved", reservationID)
		}
		_, err = tx.Exec(s.q(`UPDATE budget SET reserved = reserved - ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), amount, domainID, s.currentTenantID())
		return err
	})
}

func (s *Store) BudgetSnapshot(domainID string, limit float64) (map[string]float64, error) {
	var out map[string]float64
	err := s.Tx(func(tx *sql.Tx) error {
		if err := s.EnsureBudget(tx, domainID, limit); err != nil {
			return err
		}
		var spentLimit, reserved, committed float64
		if err := tx.QueryRow(s.q(`SELECT spent_limit, reserved, committed FROM budget WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), domainID, s.currentTenantID()).Scan(&spentLimit, &reserved, &committed); err != nil {
			return err
		}
		out = map[string]float64{
			"limit": spentLimit, "reserved": reserved, "committed": committed, "used": reserved + committed,
		}
		return nil
	})
	return out, err
}

func (s *Store) InsertOpenMembers(tx *sql.Tx, domainID, kind, caseID string, members []string) error {
	for _, member := range members {
		var existing string
		query, args := s.bindTenant(`SELECT case_id FROM open_members WHERE domain_id = ? AND case_kind = ? AND member_id = ?`, []any{domainID, kind, member}, "", true)
		err := tx.QueryRow(s.q(query), args...).Scan(&existing)
		if err == nil {
			return fmt.Errorf("item %s is already an open case of the same kind", member)
		}
		if err != sql.ErrNoRows {
			return err
		}
		if _, err := tx.Exec(s.q(`INSERT INTO open_members(domain_id, case_kind, member_id, case_id, tenant_id) VALUES (?, ?, ?, ?, ?)`), domainID, kind, member, caseID, s.currentTenantID()); err != nil {
			return fmt.Errorf("the same item is already an open case")
		}
	}
	return nil
}

func (s *Store) CloseMembers(tx *sql.Tx, caseID string) error {
	_, err := tx.Exec(s.q(`DELETE FROM open_members WHERE case_id = ? AND COALESCE(tenant_id, '') = ?`), caseID, s.currentTenantID())
	return err
}

func (s *Store) RecordDecision(tx *sql.Tx, proposalID, decisionID string) error {
	var existing string
	err := tx.QueryRow(s.q(`SELECT decision_id FROM decisions_by_proposal WHERE proposal_id = ? AND COALESCE(tenant_id, '') = ?`), proposalID, s.currentTenantID()).Scan(&existing)
	if err == nil {
		return fmt.Errorf("another person already decided this proposal; their decision stands")
	}
	if err != sql.ErrNoRows {
		return err
	}
	_, err = tx.Exec(s.q(`INSERT INTO decisions_by_proposal(proposal_id, decision_id, tenant_id) VALUES (?, ?, ?)`), proposalID, decisionID, s.currentTenantID())
	return err
}

func (s *Store) UseAuthorization(tx *sql.Tx, authID, contentHash, now string) (model.Authorization, error) {
	raw, err := s.GetTxForUpdate(tx, "authorization", authID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, fmt.Errorf("no authorization")
	}
	auth, err := Decode[model.Authorization](raw)
	if err != nil {
		return auth, err
	}
	if auth.Void || auth.Used {
		return auth, fmt.Errorf("authorization is void or already used")
	}
	if now > auth.ExpiresAt {
		return auth, fmt.Errorf("authorization expired")
	}
	if auth.ContentHash != contentHash {
		return auth, fmt.Errorf("content differs from what was authorized")
	}
	auth.Used = true
	if err := s.PutTx(tx, "authorization", auth.ID, auth); err != nil {
		return auth, err
	}
	return auth, nil
}

// LockAction reads an action inside tx and keeps other writers away from it until
// tx ends. Take it before the action's authorization, so locks never cross.
func (s *Store) LockAction(tx *sql.Tx, id string) (model.Action, error) {
	raw, err := s.GetTxForUpdate(tx, "action", id)
	if err != nil {
		return model.Action{}, err
	}
	if raw == nil {
		return model.Action{}, fmt.Errorf("unknown action")
	}
	return Decode[model.Action](raw)
}

// VoidUnsentAction voids an action and its authorization. It reports false, and
// changes nothing, when the action was already sent or is void.
func (s *Store) VoidUnsentAction(id, reason string) (bool, error) {
	changed := false
	err := s.Tx(func(tx *sql.Tx) error {
		changed = false
		action, err := s.LockAction(tx, id)
		if err != nil || !action.State.Unsent() {
			return err
		}
		action.State = model.ActionVoid
		if err := s.PutTx(tx, "action", action.ID, action); err != nil {
			return err
		}
		changed = true
		if action.AuthorizationID == "" {
			return nil
		}
		raw, err := s.GetTxForUpdate(tx, "authorization", action.AuthorizationID)
		if err != nil || raw == nil {
			return err
		}
		auth, err := Decode[model.Authorization](raw)
		if err != nil {
			return err
		}
		auth.Void = true
		auth.VoidReason = reason
		return s.PutTx(tx, "authorization", auth.ID, auth)
	})
	return changed && err == nil, err
}

// FlagUnsentAction marks an action that waits, so nobody authorizes it unseen. It
// reports false when the action was already sent or is void.
func (s *Store) FlagUnsentAction(id, reason string) (bool, error) {
	changed := false
	err := s.Tx(func(tx *sql.Tx) error {
		changed = false
		action, err := s.LockAction(tx, id)
		if err != nil || !action.State.Unsent() {
			return err
		}
		action.Flagged = true
		action.FlagReason = reason
		changed = true
		return s.PutTx(tx, "action", action.ID, action)
	})
	return changed && err == nil, err
}

func (s *Store) EnqueueWork(tx *sql.Tx, item model.WorkItem) error {
	_, err := tx.Exec(s.q(`INSERT INTO work_queue(id, case_id, kind, status, fencing_token, worker_id, lease_until, attempts, next_attempt_at, created_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		item.ID, item.CaseID, item.Kind, item.Status, nullIfEmpty(item.FencingToken), nullIfEmpty(item.WorkerID), nullIfEmpty(item.LeaseUntil), item.Attempts, nullIfEmpty(item.NextAttemptAt), item.CreatedAt, s.currentTenantID())
	if err != nil {
		return err
	}
	return s.PutTx(tx, "work", item.ID, item)
}

// ClaimWork leases the oldest waiting item. It never takes an investigation;
// ClaimWorkWhere does, within its limits.
func (s *Store) ClaimWork(workerID, token, now, leaseUntil string) (*model.WorkItem, error) {
	return s.ClaimWorkWhere(workerID, token, now, leaseUntil, WorkFilter{})
}

// ClaimWorkWhere leases the oldest waiting item that filter allows.
func (s *Store) ClaimWorkWhere(workerID, token, now, leaseUntil string, filter WorkFilter) (*model.WorkItem, error) {
	var claimed *model.WorkItem
	err := s.Tx(func(tx *sql.Tx) error {
		claimed = nil
		if err := s.lockInvestigationClaims(tx, filter); err != nil {
			return err
		}
		query := `SELECT id, case_id, kind, status, fencing_token, worker_id, lease_until, attempts, next_attempt_at, created_at, COALESCE(tenant_id, '')
			FROM work_queue
			WHERE (status = 'ready' OR (status = 'leased' AND lease_until IS NOT NULL AND lease_until < ?))
			AND (next_attempt_at IS NULL OR next_attempt_at <= ?)`
		args := []any{now, now}
		// A tenant-bound view, or a process with AGENT_FACTORY_TENANT_ID, claims
		// only that tenant. An unbound process with no tenant env claims every
		// tenant so the worker pool can dispatch WithTenant.
		if s.tenantBound || s.currentTenantID() != "" {
			if clause, extra := s.tenantClause(""); clause != "" {
				query += clause
				args = append(args, extra...)
			}
		}
		allowed, extra := filter.clause(now)
		query += allowed
		args = append(args, extra...)
		query += `
			ORDER BY created_at, id`
		query += workClaimSuffix(s.dialect)
		row := tx.QueryRow(s.q(query), args...)
		item, err := scanWork(row)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		// A worker for every tenant still reads and writes the item as its own tenant.
		owner := s
		if !s.tenantBound {
			owner = s.For(WithTenant(context.Background(), item.TenantID))
		}
		raw, err := owner.GetTx(tx, "work", item.ID)
		if err != nil {
			return err
		}
		item.Trace, _ = raw["trace"].(string)
		item.AttemptTrace, _ = raw["attempt_trace"].(string)
		// The record still says leased when a worker lost the work without failing it.
		item.TakenOver = raw["status"] == "leased"
		item.Status = "leased"
		item.WorkerID = workerID
		item.FencingToken = token
		item.LeaseUntil = leaseUntil
		item.Attempts++
		if _, err := tx.Exec(s.q(`UPDATE work_queue SET status = ?, worker_id = ?, fencing_token = ?, lease_until = ?, attempts = ? WHERE id = ? AND COALESCE(tenant_id, '') = ?`),
			item.Status, item.WorkerID, item.FencingToken, item.LeaseUntil, item.Attempts, item.ID, item.TenantID); err != nil {
			return err
		}
		if err := owner.PutTx(tx, "work", item.ID, item); err != nil {
			return err
		}
		claimed = &item
		return nil
	})
	return claimed, err
}

// NoteWorkAttempt records the trace of the attempt that holds the lease, so the
// next attempt can link to it. It does nothing when the lease is gone.
func (s *Store) NoteWorkAttempt(workID, token, traceparent string) error {
	return s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, false)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil || !held {
			return err
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil || raw == nil {
			return err
		}
		raw["attempt_trace"] = traceparent
		return s.PutTx(tx, "work", workID, raw)
	})
}

func (s *Store) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	ok := false
	err := s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, false)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil || !held {
			return err
		}
		n, err := s.execFencedWork(tx, `UPDATE work_queue SET status = 'done' WHERE id = ? AND COALESCE(tenant_id, '') = ? AND fencing_token = ?`, workID, s.currentTenantID(), token)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["status"] = "done"
			if err := s.PutTx(tx, "work", workID, raw); err != nil {
				return err
			}
		}
		if err := s.PutTx(tx, "work_result", workID, result); err != nil {
			return err
		}
		ok = true
		return nil
	})
	return ok, err
}

// RequeueWork returns a held job to ready immediately and undoes the claim
// attempt. It is used when a worker shuts down before the job finishes.
func (s *Store) RequeueWork(workID, token string) error {
	return s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, false)
		if err != nil || !held {
			return err
		}
		n, err := s.execFencedWork(tx, `UPDATE work_queue SET status = 'ready', fencing_token = NULL, worker_id = NULL, lease_until = NULL, next_attempt_at = NULL, attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END WHERE id = ? AND COALESCE(tenant_id, '') = ? AND fencing_token = ?`, workID, s.currentTenantID(), token)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["status"] = "ready"
			raw["fencing_token"] = ""
			raw["worker_id"] = ""
			raw["lease_until"] = ""
			raw["next_attempt_at"] = ""
			if attempts, ok := raw["attempts"].(float64); ok && attempts > 0 {
				raw["attempts"] = attempts - 1
			}
			return s.PutTx(tx, "work", workID, raw)
		}
		return nil
	})
}

func (s *Store) FailWork(workID, token, nextAttempt string) error {
	return s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, false)
		if err != nil || !held {
			return err
		}
		n, err := s.execFencedWork(tx, `UPDATE work_queue SET status = 'ready', fencing_token = NULL, worker_id = NULL, lease_until = NULL, next_attempt_at = ? WHERE id = ? AND COALESCE(tenant_id, '') = ? AND fencing_token = ?`, nextAttempt, workID, s.currentTenantID(), token)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["status"] = "ready"
			raw["fencing_token"] = ""
			raw["worker_id"] = ""
			raw["lease_until"] = ""
			raw["next_attempt_at"] = nextAttempt
			return s.PutTx(tx, "work", workID, raw)
		}
		return nil
	})
}

func (s *Store) WorkFenceMatches(workID, token string) (bool, error) {
	var current sql.NullString
	var status string
	err := s.reader().QueryRow(s.q(`SELECT fencing_token, status FROM work_queue WHERE id = ? AND COALESCE(tenant_id, '') = ?`), workID, s.currentTenantID()).Scan(&current, &status)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == "leased" && current.Valid && current.String == token, nil
}

func (s *Store) DeadLetterWork(workID, token string) error {
	return s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, false)
		if err != nil || !held {
			return err
		}
		n, err := s.execFencedWork(tx, `UPDATE work_queue SET status = 'dead', fencing_token = NULL, worker_id = NULL, lease_until = NULL WHERE id = ? AND COALESCE(tenant_id, '') = ? AND fencing_token = ?`, workID, s.currentTenantID(), token)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["status"] = "dead"
			raw["fencing_token"] = ""
			raw["worker_id"] = ""
			raw["lease_until"] = ""
			return s.PutTx(tx, "work", workID, raw)
		}
		return nil
	})
}

func scanWorkRows(rows *sql.Rows) ([]model.WorkItem, error) {
	var out []model.WorkItem
	for rows.Next() {
		var item model.WorkItem
		var fencing, worker, lease, next sql.NullString
		if err := rows.Scan(&item.ID, &item.CaseID, &item.Kind, &item.Status, &fencing, &worker, &lease, &item.Attempts, &next, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.FencingToken = fencing.String
		item.WorkerID = worker.String
		item.LeaseUntil = lease.String
		item.NextAttemptAt = next.String
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListWorkQueue returns work items, optionally filtered by status.
func (s *Store) ListWorkQueue(status string, limit, offset int) ([]model.WorkItem, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query := `SELECT id, case_id, kind, status, fencing_token, worker_id, lease_until, attempts, next_attempt_at, created_at FROM work_queue WHERE 1=1`
	args := []any{}
	if strings.TrimSpace(status) != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` ORDER BY created_at, id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	var out []model.WorkItem
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		got, err := scanWorkRows(rows)
		out = got
		return err
	})
	return out, err
}

// RetryDeadWork moves a dead-lettered job back to ready.
func (s *Store) RetryDeadWork(workID string) error {
	return s.Tx(func(tx *sql.Tx) error {
		query := `UPDATE work_queue SET status = 'ready', fencing_token = NULL, worker_id = NULL, lease_until = NULL, next_attempt_at = NULL WHERE id = ? AND status = 'dead'`
		args := []any{workID}
		if clause, extra := s.tenantClause(""); clause != "" {
			query += clause
			args = append(args, extra...)
		}
		res, err := tx.Exec(s.q(query), args...)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("dead-letter job %s was not found", workID)
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["status"] = "ready"
			raw["fencing_token"] = ""
			raw["worker_id"] = ""
			raw["lease_until"] = ""
			raw["next_attempt_at"] = ""
			return s.PutTx(tx, "work", workID, raw)
		}
		return nil
	})
}

func (s *Store) RecoverLeases(now string) error {
	_, err := s.db.Exec(s.q(`UPDATE work_queue SET status = 'ready', fencing_token = NULL, worker_id = NULL WHERE status = 'leased' AND lease_until IS NOT NULL AND lease_until < ? AND COALESCE(tenant_id, '') = ?`), now, s.currentTenantID())
	return err
}

// LiveLeasedCases returns case ids whose work lease is still unexpired.
func (s *Store) LiveLeasedCases(now string) (map[string]bool, error) {
	query := `SELECT case_id FROM work_queue WHERE status = 'leased' AND lease_until IS NOT NULL AND lease_until >= ?`
	args := []any{now}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var caseID string
		if err := rows.Scan(&caseID); err != nil {
			return nil, err
		}
		if caseID != "" {
			out[caseID] = true
		}
	}
	return out, rows.Err()
}

func (s *Store) RenewLease(workID, token, leaseUntil string) (bool, error) {
	ok := false
	err := s.Tx(func(tx *sql.Tx) error {
		held, err := s.lockHeldWork(tx, workID, token, true)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil || !held {
			return err
		}
		n, err := s.execFencedWork(tx, `UPDATE work_queue SET lease_until = ? WHERE id = ? AND COALESCE(tenant_id, '') = ? AND fencing_token = ? AND status = 'leased'`, leaseUntil, workID, s.currentTenantID(), token)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		raw, err := s.GetTx(tx, "work", workID)
		if err != nil {
			return err
		}
		if raw != nil {
			raw["lease_until"] = leaseUntil
			if err := s.PutTx(tx, "work", workID, raw); err != nil {
				return err
			}
		}
		ok = true
		return nil
	})
	return ok, err
}

func (s *Store) RecordUsage(id, domainID, role string, prompt, completion, reasoning, total int, cost float64, createdAt string) error {
	_, err := s.db.Exec(s.q(`INSERT INTO model_usage(id, domain_id, role, prompt_tokens, completion_tokens, reasoning_tokens, total_tokens, cost, created_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO NOTHING`), id, domainID, role, prompt, completion, reasoning, total, cost, createdAt, s.currentTenantID())
	return err
}

func (s *Store) UsageTotals(domainID string) (map[string]float64, error) {
	query := `SELECT COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0), COALESCE(SUM(reasoning_tokens),0), COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost),0), COUNT(*) FROM model_usage`
	args := []any{}
	if domainID != "" {
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	}
	query, args = s.bindTenant(query, args, "", domainID != "")
	var prompt, completion, reasoning, total, calls float64
	var cost float64
	err := s.reader().QueryRow(s.q(query), args...).Scan(&prompt, &completion, &reasoning, &total, &cost, &calls)
	if err != nil {
		return nil, err
	}
	return map[string]float64{
		"prompt_tokens": prompt, "completion_tokens": completion, "reasoning_tokens": reasoning,
		"total_tokens": total, "cost": cost, "calls": calls,
	}, nil
}

func (s *Store) ConsumeStanding(tx *sql.Tx, permID string, amount float64, now string) (model.StandingPermission, error) {
	raw, err := s.GetTxForUpdate(tx, "permission", permID)
	if err != nil {
		return model.StandingPermission{}, err
	}
	if raw == nil {
		return model.StandingPermission{}, fmt.Errorf("unknown standing permission")
	}
	perm, err := Decode[model.StandingPermission](raw)
	if err != nil {
		return perm, err
	}
	if perm.Withdrawn || !perm.Active {
		return perm, fmt.Errorf("standing permission was withdrawn")
	}
	if perm.EndsAt != "" && now > perm.EndsAt {
		return perm, fmt.Errorf("standing permission expired")
	}
	if perm.MaxAmount > 0 && amount > perm.MaxAmount {
		return perm, fmt.Errorf("standing permission does not cover this amount")
	}
	perm.Uses++
	if err := s.PutTx(tx, "permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (s *Store) HasOpenWork(caseID string) (bool, error) {
	var n int
	err := s.reader().QueryRow(s.q(openWorkSQL), caseID, s.currentTenantID()).Scan(&n)
	return n > 0, err
}

// HasOpenWorkTx is HasOpenWork inside a transaction.
func (s *Store) HasOpenWorkTx(tx *sql.Tx, caseID string) (bool, error) {
	var n int
	err := tx.QueryRow(s.q(openWorkSQL), caseID, s.currentTenantID()).Scan(&n)
	return n > 0, err
}

const openWorkSQL = `SELECT COUNT(*) FROM work_queue WHERE case_id = ? AND status IN ('ready', 'leased') AND COALESCE(tenant_id, '') = ?`

// workClaimSuffix is the claim lock clause. PostgreSQL requires LIMIT before
// FOR UPDATE SKIP LOCKED.
func workClaimSuffix(dialect Dialect) string {
	if dialect == Postgres {
		return ` LIMIT 1 FOR UPDATE SKIP LOCKED`
	}
	return ` LIMIT 1`
}

// lockHeldWork reads the work row and, on PostgreSQL, locks it. held is true
// only when the stored fencing token matches token. requireLeased also requires
// status leased, which RenewLease uses.
func (s *Store) lockHeldWork(tx *sql.Tx, workID, token string, requireLeased bool) (bool, error) {
	query := `SELECT fencing_token, status FROM work_queue WHERE id = ? AND COALESCE(tenant_id, '') = ?`
	if s.dialect == Postgres {
		query += ` FOR UPDATE`
	}
	var current sql.NullString
	var status string
	err := tx.QueryRow(s.q(query), workID, s.currentTenantID()).Scan(&current, &status)
	if err != nil {
		return false, err
	}
	if !current.Valid || current.String != token {
		return false, nil
	}
	if requireLeased && status != "leased" {
		return false, nil
	}
	return true, nil
}

func (s *Store) execFencedWork(tx *sql.Tx, query string, args ...any) (int64, error) {
	res, err := tx.Exec(s.q(query), args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanWork(row *sql.Row) (model.WorkItem, error) {
	var item model.WorkItem
	var fence, worker, lease, next sql.NullString
	err := row.Scan(&item.ID, &item.CaseID, &item.Kind, &item.Status, &fence, &worker, &lease, &item.Attempts, &next, &item.CreatedAt, &item.TenantID)
	item.FencingToken = fence.String
	item.WorkerID = worker.String
	item.LeaseUntil = lease.String
	item.NextAttemptAt = next.String
	return item, err
}

func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// ActivateConfiguration puts a configuration in force together with the lesson it
// was made for and the lessons that go off for it: all of them, or nothing.
func (s *Store) ActivateConfiguration(domain model.Domain, lesson model.Lesson, config model.Configuration, off ...model.Lesson) error {
	// The caller's domain may hold live credentials, which it still needs.
	domain.ActionTargets = append([]model.ActionTarget(nil), domain.ActionTargets...)
	domain.MCP = append([]model.MCPServer(nil), domain.MCP...)
	if err := s.VaultDomainSecrets(&domain); err != nil {
		return err
	}
	return s.Tx(func(tx *sql.Tx) error {
		for _, other := range off {
			if err := s.PutTx(tx, "lesson", other.ID, other); err != nil {
				return err
			}
		}
		if err := s.PutTx(tx, "lesson", lesson.ID, lesson); err != nil {
			return err
		}
		return s.putInForceTx(tx, domain, config)
	})
}

func MustJSON(v any) string {
	b, err := canonical.JSON(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func ParseTime(v string) time.Time {
	t, err := clock.Parse(v)
	if err != nil {
		return time.Time{}
	}
	return t
}

func UnmarshalMap(raw string) map[string]any {
	var out map[string]any
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}
