package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

func schemaV26SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS outcome_audit (
			tenant_id TEXT NOT NULL DEFAULT '',
			seq INTEGER NOT NULL,
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			prev_hash TEXT NOT NULL,
			hash TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, seq)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_outcome_audit_id
			ON outcome_audit (tenant_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_outcome_audit_domain
			ON outcome_audit (tenant_id, domain_id, seq)`,
	}
}

func schemaV26DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_outcome_audit_domain`,
		`DROP INDEX IF EXISTS idx_outcome_audit_id`,
		`DROP TABLE IF EXISTS outcome_audit`,
	}
}

func (s *Store) applySchemaV26() error {
	return s.execAll(schemaV26SQL())
}

func (s *Store) MigrateDownV26() error {
	return s.execAll(schemaV26DownSQL())
}

const outcomeAuditLockSalt = 673026

func outcomeAuditLockKey(tenant string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("outcome_audit:" + tenant))
	return int64(h.Sum64()&0x7fffffffffffffff) ^ outcomeAuditLockSalt
}

// AppendOutcomeAudit writes one append-only hash-chained audit row.
func (s *Store) AppendOutcomeAudit(entry model.OutcomeAuditEntry) (model.OutcomeAuditEntry, error) {
	var out model.OutcomeAuditEntry
	var last error
	for attempt := 0; attempt < 12; attempt++ {
		last = s.appendOutcomeAuditOnce(entry, &out)
		if last == nil {
			return out, nil
		}
		if s.dialect == SQLite && IsBusy(last) {
			continue
		}
		if isUniqueConflict(last) {
			continue
		}
		return model.OutcomeAuditEntry{}, last
	}
	return model.OutcomeAuditEntry{}, last
}

func (s *Store) appendOutcomeAuditOnce(entry model.OutcomeAuditEntry, out *model.OutcomeAuditEntry) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == Postgres {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, outcomeAuditLockKey(s.tenantKey())); err != nil {
			return err
		}
	}
	var seq int
	var prev string
	row := tx.QueryRow(s.q(`SELECT seq, hash FROM outcome_audit WHERE tenant_id = ? ORDER BY seq DESC LIMIT 1`), s.tenantKey())
	switch scanErr := row.Scan(&seq, &prev); scanErr {
	case nil:
	case sql.ErrNoRows:
		seq, prev = 0, ""
	default:
		return scanErr
	}
	entry.Seq = seq + 1
	entry.PrevHash = prev
	payload := auditPayload(entry)
	hash, err := canonical.Hash(payload)
	if err != nil {
		return err
	}
	entry.Hash = hash
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(s.q(`INSERT INTO outcome_audit(tenant_id, seq, id, domain_id, kind, body, prev_hash, hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		s.tenantKey(), entry.Seq, entry.ID, entry.DomainID, entry.Kind, string(raw), entry.PrevHash, entry.Hash, entry.CreatedAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*out = entry
	return nil
}

// ListOutcomeAudit returns the hash-chained trail for one domain, oldest first.
func (s *Store) ListOutcomeAudit(domainID string) ([]model.OutcomeAuditEntry, error) {
	query := `SELECT body FROM outcome_audit WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY seq ASC`
	var out []model.OutcomeAuditEntry
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				return err
			}
			item, err := scanJSON[model.OutcomeAuditEntry](body)
			if err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	return out, err
}

// VerifyOutcomeAudit recomputes every hash and fails closed on tamper.
func (s *Store) VerifyOutcomeAudit(domainID string) error {
	query := `SELECT seq, body, prev_hash, hash FROM outcome_audit WHERE tenant_id = ? ORDER BY seq ASC`
	prev := ""
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), s.tenantKey())
		if err != nil {
			return err
		}
		defer rows.Close()
		prev = ""
		for rows.Next() {
			var seq int
			var body, storedPrev, storedHash string
			if err := rows.Scan(&seq, &body, &storedPrev, &storedHash); err != nil {
				return err
			}
			item, err := scanJSON[model.OutcomeAuditEntry](body)
			if err != nil {
				return err
			}
			if item.Seq != seq || item.PrevHash != storedPrev || item.Hash != storedHash {
				return fmt.Errorf("outcome audit tampered at seq %d: stored columns differ from the body", seq)
			}
			if storedPrev != prev {
				return fmt.Errorf("outcome audit tampered at seq %d: previous hash mismatch", seq)
			}
			want, err := canonical.Hash(auditPayload(item))
			if err != nil {
				return err
			}
			if storedHash != want {
				return fmt.Errorf("outcome audit tampered at seq %d: hash mismatch", seq)
			}
			prev = storedHash
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if domainID == "" {
		return nil
	}
	_, err = s.ListOutcomeAudit(domainID)
	return err
}

// TamperOutcomeAuditForTest rewrites one stored hash. Tests use it to prove
// verification fails closed. Production code never calls it.
func (s *Store) TamperOutcomeAuditForTest(seq int, hash string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE outcome_audit SET hash = ? WHERE tenant_id = ? AND seq = ?`), hash, s.tenantKey(), seq)
		return err
	})
}

func auditPayload(entry model.OutcomeAuditEntry) map[string]any {
	ids := append([]string{}, entry.VerificationIDs...)
	detail := entry.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return map[string]any{
		"seq":              entry.Seq,
		"id":               entry.ID,
		"domain_id":        entry.DomainID,
		"kind":             entry.Kind,
		"finding_id":       entry.FindingID,
		"finding_type":     entry.FindingType,
		"verification_ids": ids,
		"action_id":        entry.ActionID,
		"outcome_id":       entry.OutcomeID,
		"score_id":         entry.ScoreID,
		"trust_from":       entry.TrustFrom,
		"trust_to":         entry.TrustTo,
		"rollback_id":      entry.RollbackID,
		"detail":           detail,
		"prev_hash":        entry.PrevHash,
		"created_at":       entry.CreatedAt,
	}
}
