package store

import (
	"database/sql"

	"github.com/idristarwala/agent-factory/internal/model"
)

// investigationClaimLockKey serializes investigation claims on PostgreSQL, so two
// nodes cannot both take the last free slot.
const investigationClaimLockKey int64 = 0x61665f696e7665

// WorkFilter narrows what one claim may take. The zero value takes everything
// but investigations, whose number is limited.
type WorkFilter struct {
	// Investigations also allows investigations.
	Investigations bool
	// OnlyInvestigations allows nothing else.
	OnlyInvestigations bool
	// ID, when set, allows only that item.
	ID string
	// MaxInvestigations and MaxPerTenant limit how many investigations may be
	// leased at once across every node that shares the database.
	MaxInvestigations int
	MaxPerTenant      int
}

func (w WorkFilter) clause(now string) (string, []any) {
	query, args := "", []any{}
	if w.ID != "" {
		query += ` AND id = ?`
		args = append(args, w.ID)
	}
	if !w.Investigations && !w.OnlyInvestigations {
		return query + ` AND kind <> ?`, append(args, model.WorkInvestigation)
	}
	if w.OnlyInvestigations {
		query += ` AND kind = ?`
		args = append(args, model.WorkInvestigation)
	}
	running := `(SELECT COUNT(*) FROM work_queue AS busy WHERE busy.kind = ? AND busy.status = 'leased' AND busy.lease_until >= ?`
	query += ` AND (kind <> ? OR (` + running + `) < ? AND ` + running + ` AND COALESCE(busy.tenant_id, '') = COALESCE(work_queue.tenant_id, '')) < ?))`
	return query, append(args, model.WorkInvestigation,
		model.WorkInvestigation, now, w.MaxInvestigations,
		model.WorkInvestigation, now, w.MaxPerTenant)
}

// lockInvestigationClaims takes the claim lock when an investigation might be
// claimed. Other claims stay free of it.
func (s *Store) lockInvestigationClaims(tx *sql.Tx, w WorkFilter) error {
	if s.dialect != Postgres || (!w.Investigations && !w.OnlyInvestigations) {
		return nil
	}
	var waiting bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM work_queue WHERE kind = $1 AND status IN ('ready', 'leased'))`, model.WorkInvestigation).Scan(&waiting); err != nil || !waiting {
		return err
	}
	_, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, investigationClaimLockKey)
	return err
}

// CountWaitingInvestigations counts this tenant's investigations that no worker
// has started.
func (s *Store) CountWaitingInvestigations(tx *sql.Tx) (int, error) {
	query, args := s.bindTenant(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND status = 'ready'`, []any{model.WorkInvestigation}, "", true)
	var n int
	err := tx.QueryRow(s.q(query), args...).Scan(&n)
	return n, err
}

// WorkExists reports whether an item is in this tenant's queue, finished or not.
func (s *Store) WorkExists(tx *sql.Tx, id string) (bool, error) {
	query, args := s.bindTenant(`SELECT COUNT(*) FROM work_queue WHERE id = ?`, []any{id}, "", true)
	var n int
	err := tx.QueryRow(s.q(query), args...).Scan(&n)
	return n > 0, err
}

// HoldsWork reports whether token still holds the lease on an item.
func (s *Store) HoldsWork(workID, token string) (bool, error) {
	held := false
	err := s.Tx(func(tx *sql.Tx) error {
		var err error
		held, err = s.lockHeldWork(tx, workID, token, true)
		return err
	})
	return held, err
}

// Recall returns the result stored under an idempotency key, or nil.
func (s *Store) Recall(key string) (map[string]any, error) {
	query, args := s.bindTenant(`SELECT result FROM idempotency WHERE key = ?`, []any{key}, "", true)
	var body string
	err := s.reader().QueryRow(s.q(query), args...).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return scanJSON[map[string]any](body)
}

// DeleteRecord removes one record of this tenant.
func (s *Store) DeleteRecord(kind, id string) error {
	query, args := s.bindTenant(`DELETE FROM records WHERE kind = ? AND id = ?`, []any{kind, id}, "", true)
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(query), args...)
		return err
	})
}
