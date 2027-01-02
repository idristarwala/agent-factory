package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
)

func schemaV28SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS discovery_memory (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_discovery_memory_fp
			ON discovery_memory (tenant_id, domain_id, scope, kind, fingerprint)`,
		`CREATE INDEX IF NOT EXISTS idx_discovery_memory_domain
			ON discovery_memory (tenant_id, domain_id, kind, created_at)`,
		`CREATE TABLE IF NOT EXISTS discovery_traces (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			investigation_id TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_discovery_traces_inv
			ON discovery_traces (tenant_id, investigation_id, created_at)`,
	}
}

func schemaV28DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_discovery_traces_inv`,
		`DROP TABLE IF EXISTS discovery_traces`,
		`DROP INDEX IF EXISTS idx_discovery_memory_domain`,
		`DROP INDEX IF EXISTS idx_discovery_memory_fp`,
		`DROP TABLE IF EXISTS discovery_memory`,
	}
}

func (s *Store) applySchemaV28() error {
	return s.execAll(schemaV28SQL())
}

func (s *Store) MigrateDownV28() error {
	return s.execAll(schemaV28DownSQL())
}

// DeleteDiscoveryMemory removes one memory row for this tenant.
func (s *Store) DeleteDiscoveryMemory(domainID, scope, kind, fingerprint string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM discovery_memory WHERE tenant_id = ? AND domain_id = ? AND scope = ? AND kind = ? AND fingerprint = ?`),
			s.tenantKey(), domainID, scope, kind, fingerprint)
		return err
	})
}

// PutDiscoveryMemory stores one cross-run discovery memory row.
// The same tenant, domain, scope, kind, and fingerprint replace the earlier row.
func (s *Store) PutDiscoveryMemory(entry model.DiscoveryMemoryEntry) error {
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO discovery_memory(id, domain_id, kind, fingerprint, scope, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, domain_id, scope, kind, fingerprint) DO UPDATE SET body = excluded.body, created_at = excluded.created_at, id = excluded.id`),
			entry.ID, entry.DomainID, entry.Kind, entry.Fingerprint, entry.Scope, string(raw), entry.CreatedAt, s.tenantKey())
		return err
	})
}

// ListDiscoveryMemory returns memory for one domain. An empty kind returns every kind.
// Scope "" is the shared domain memory. A non-empty scope is isolated, for sealed runs.
func (s *Store) ListDiscoveryMemory(domainID, kind, scope string) ([]model.DiscoveryMemoryEntry, error) {
	query := `SELECT body FROM discovery_memory WHERE tenant_id = ? AND domain_id = ? AND scope = ?`
	args := []any{s.tenantKey(), domainID, scope}
	if kind != "" {
		query += ` AND kind = ?`
		args = append(args, kind)
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DiscoveryMemoryEntry
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.DiscoveryMemoryEntry](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if out == nil {
		out = []model.DiscoveryMemoryEntry{}
	}
	return out, rows.Err()
}

// PutDiscoveryTrace stores one hypothesis trace.
func (s *Store) PutDiscoveryTrace(trace model.DiscoveryHypothesisTrace) error {
	raw, err := json.Marshal(trace)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO discovery_traces(id, domain_id, investigation_id, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET body = excluded.body`),
			trace.ID, trace.DomainID, trace.InvestigationID, string(raw), trace.CreatedAt, s.tenantKey())
		return err
	})
}

// ListDiscoveryTraces returns traces for one investigation.
func (s *Store) ListDiscoveryTraces(investigationID string) ([]model.DiscoveryHypothesisTrace, error) {
	rows, err := s.reader().Query(s.q(`SELECT body FROM discovery_traces WHERE tenant_id = ? AND investigation_id = ? ORDER BY created_at, id`), s.tenantKey(), investigationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DiscoveryHypothesisTrace
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		rec, err := scanJSON[model.DiscoveryHypothesisTrace](body)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if out == nil {
		out = []model.DiscoveryHypothesisTrace{}
	}
	return out, rows.Err()
}

// GetDiscoveryMemory loads one memory row by id.
func (s *Store) GetDiscoveryMemory(id string) (model.DiscoveryMemoryEntry, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM discovery_memory WHERE tenant_id = ? AND id = ?`), s.tenantKey(), id).Scan(&body)
	if err == sql.ErrNoRows {
		return model.DiscoveryMemoryEntry{}, fmt.Errorf("discovery memory %s not found", id)
	}
	if err != nil {
		return model.DiscoveryMemoryEntry{}, err
	}
	return scanJSON[model.DiscoveryMemoryEntry](body)
}
