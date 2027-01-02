package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

func (s *Store) tenantKey() string {
	return s.currentTenantID()
}

func scanJSON[T any](body string) (T, error) {
	var out T
	err := json.Unmarshal([]byte(body), &out)
	return out, err
}

// InsertHypothesis registers a hypothesis if the fingerprint is new.
// The second return is false when an identical row already exists.
func (s *Store) InsertHypothesis(rec model.HypothesisRecord) (model.HypothesisRecord, bool, error) {
	raw, err := json.Marshal(rec)
	if err != nil {
		return rec, false, err
	}
	tenant := s.tenantKey()
	inserted := false
	err = s.Tx(func(tx *sql.Tx) error {
		res, execErr := tx.Exec(s.q(`INSERT INTO hypothesis_ledger(id, domain_id, investigation_id, fingerprint, snapshot_hash, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, domain_id, snapshot_hash, fingerprint) DO NOTHING`),
			rec.ID, rec.DomainID, rec.InvestigationID, rec.Fingerprint, rec.SnapshotHash, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt, tenant)
		if execErr != nil {
			return execErr
		}
		n, _ := res.RowsAffected()
		inserted = n > 0
		return nil
	})
	if err != nil {
		return rec, false, err
	}
	if inserted {
		return rec, true, nil
	}
	existing, getErr := s.GetHypothesisByFingerprint(rec.DomainID, rec.SnapshotHash, rec.Fingerprint)
	if getErr != nil {
		return rec, false, getErr
	}
	if existing == nil {
		return rec, false, fmt.Errorf("hypothesis conflict without stored row")
	}
	return *existing, false, nil
}

// UpdateHypothesis writes a previously registered ledger row.
func (s *Store) UpdateHypothesis(rec model.HypothesisRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	query, args := s.bindTenant(`UPDATE hypothesis_ledger SET status = ?, body = ?, updated_at = ? WHERE id = ?`, []any{rec.Status, string(raw), rec.UpdatedAt, rec.ID}, "", true)
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(query), args...)
		return err
	})
}

// GetHypothesisByFingerprint loads one ledger row.
func (s *Store) GetHypothesisByFingerprint(domainID, snapshotHash, fingerprint string) (*model.HypothesisRecord, error) {
	query := `SELECT body FROM hypothesis_ledger WHERE domain_id = ? AND snapshot_hash = ? AND fingerprint = ? AND tenant_id = ?`
	var body string
	err := s.reader().QueryRow(s.q(query), domainID, snapshotHash, fingerprint, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.HypothesisRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListHypotheses returns ledger rows for a domain and optional investigation.
func (s *Store) ListHypotheses(domainID, investigationID string) ([]model.HypothesisRecord, error) {
	query := `SELECT body FROM hypothesis_ledger WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if investigationID != "" {
		query += ` AND investigation_id = ?`
		args = append(args, investigationID)
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.HypothesisRecord
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.HypothesisRecord](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// CountTriedHypotheses returns ledger rows that count toward FDR.
// Execution failures are stored separately and are excluded.
func (s *Store) CountTriedHypotheses(domainID, investigationID string) (int, error) {
	query := `SELECT COUNT(*) FROM hypothesis_ledger WHERE tenant_id = ? AND status NOT IN ('duplicate')`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if investigationID != "" {
		query += ` AND investigation_id = ?`
		args = append(args, investigationID)
	}
	var n int
	err := s.reader().QueryRow(s.q(query), args...).Scan(&n)
	return n, err
}

// PutFinding stores one shared investigation finding.
func (s *Store) PutFinding(f model.InvestigationFinding) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO investigation_findings(id, investigation_id, domain_id, round, author_id, kind, execution_status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET body = excluded.body, execution_status = excluded.execution_status, kind = excluded.kind`),
			f.ID, f.InvestigationID, f.DomainID, f.Round, f.AuthorID, f.Kind, f.ExecutionStatus, string(raw), f.CreatedAt, s.tenantKey())
		return err
	})
}

// ListFindings returns blackboard rows for one investigation.
func (s *Store) ListFindings(investigationID string) ([]model.InvestigationFinding, error) {
	query := `SELECT body FROM investigation_findings WHERE investigation_id = ? AND tenant_id = ? ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), investigationID, s.tenantKey())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.InvestigationFinding
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.InvestigationFinding](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PutRound stores one coordinator round.
func (s *Store) PutRound(r model.InvestigationRound) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO investigation_rounds(id, investigation_id, round, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, investigation_id, round) DO UPDATE SET body = excluded.body`),
			r.ID, r.InvestigationID, r.Round, string(raw), r.CreatedAt, s.tenantKey())
		return err
	})
}

// ListRounds returns persisted rounds for an investigation.
func (s *Store) ListRounds(investigationID string) ([]model.InvestigationRound, error) {
	query := `SELECT body FROM investigation_rounds WHERE investigation_id = ? AND tenant_id = ? ORDER BY round`
	rows, err := s.reader().Query(s.q(query), investigationID, s.tenantKey())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.InvestigationRound
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.InvestigationRound](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PutPartition stores one partition row.
func (s *Store) PutPartition(p model.InvestigationPartition) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO investigation_partitions(id, investigation_id, partition_key, status, holder, fencing_token, lease_until, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, investigation_id, partition_key) DO UPDATE SET status = excluded.status, holder = excluded.holder, fencing_token = excluded.fencing_token, lease_until = excluded.lease_until, body = excluded.body, updated_at = excluded.updated_at`),
			p.ID, p.InvestigationID, p.PartitionKey, p.Status, p.Holder, p.FencingToken, p.LeaseUntil, string(raw), p.CreatedAt, p.UpdatedAt, s.tenantKey())
		return err
	})
}

// ListPartitions returns partitions for an investigation.
func (s *Store) ListPartitions(investigationID string) ([]model.InvestigationPartition, error) {
	query := `SELECT body FROM investigation_partitions WHERE investigation_id = ? AND tenant_id = ? ORDER BY partition_key`
	rows, err := s.reader().Query(s.q(query), investigationID, s.tenantKey())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.InvestigationPartition
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.InvestigationPartition](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ClaimPartition takes a fenced lease on a pending or expired partition.
func (s *Store) ClaimPartition(investigationID, partitionKey, holder, fencing string, ttl time.Duration, now time.Time) (model.InvestigationPartition, bool, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out model.InvestigationPartition
	held, contended, takenOver := false, false, false
	err := s.Tx(func(tx *sql.Tx) error {
		query := `SELECT body FROM investigation_partitions WHERE investigation_id = ? AND partition_key = ? AND tenant_id = ?`
		if s.dialect == Postgres {
			query += ` FOR UPDATE`
		}
		var body string
		err := tx.QueryRow(s.q(query), investigationID, partitionKey, s.tenantKey()).Scan(&body)
		if err != nil {
			return err
		}
		part, err := scanJSON[model.InvestigationPartition](body)
		if err != nil {
			return err
		}
		// A retried transaction starts over.
		held, contended, takenOver = false, false, false
		if part.Status == "completed" {
			out = part
			held = false
			return nil
		}
		expired := part.LeaseUntil == ""
		if part.LeaseUntil != "" {
			if parsed, parseErr := clock.Parse(part.LeaseUntil); parseErr == nil {
				expired = !parsed.After(now)
			}
		}
		if part.Holder != "" && part.Holder != holder && !expired {
			out = part
			contended = true
			return nil
		}
		takenOver = part.Holder != "" && part.Holder != holder
		part.Holder = holder
		part.FencingToken = fencing
		part.LeaseUntil = clock.Format(now.Add(ttl))
		part.Status = "running"
		part.UpdatedAt = clock.Format(now)
		raw, err := json.Marshal(part)
		if err != nil {
			return err
		}
		_, err = tx.Exec(s.q(`UPDATE investigation_partitions SET status = ?, holder = ?, fencing_token = ?, lease_until = ?, body = ?, updated_at = ? WHERE investigation_id = ? AND partition_key = ? AND tenant_id = ?`),
			part.Status, part.Holder, part.FencingToken, part.LeaseUntil, string(raw), part.UpdatedAt, investigationID, partitionKey, s.tenantKey())
		if err != nil {
			return err
		}
		out = part
		held = true
		return nil
	})
	if err == nil && contended {
		obs.IncPartitionLeaseContention()
	}
	if err == nil && takenOver {
		obs.IncPartitionLeaseExpired()
	}
	return out, held, err
}

// CompletePartition commits a result only when the fencing token still matches.
func (s *Store) CompletePartition(part model.InvestigationPartition, fencing string) error {
	return s.Tx(func(tx *sql.Tx) error {
		query := `SELECT fencing_token, body FROM investigation_partitions WHERE investigation_id = ? AND partition_key = ? AND tenant_id = ?`
		if s.dialect == Postgres {
			query += ` FOR UPDATE`
		}
		var currentFence, body string
		if err := tx.QueryRow(s.q(query), part.InvestigationID, part.PartitionKey, s.tenantKey()).Scan(&currentFence, &body); err != nil {
			return err
		}
		if currentFence != fencing {
			return fmt.Errorf("stale fencing token")
		}
		raw, err := json.Marshal(part)
		if err != nil {
			return err
		}
		_, err = tx.Exec(s.q(`UPDATE investigation_partitions SET status = ?, body = ?, updated_at = ? WHERE investigation_id = ? AND partition_key = ? AND tenant_id = ? AND fencing_token = ?`),
			part.Status, string(raw), part.UpdatedAt, part.InvestigationID, part.PartitionKey, s.tenantKey(), fencing)
		return err
	})
}
