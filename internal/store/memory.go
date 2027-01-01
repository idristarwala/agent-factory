package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func scanMemory(scanner interface{ Scan(dest ...any) error }) (model.MemoryRecord, error) {
	var rec model.MemoryRecord
	var quarantined, archived, policy int
	var sourceCase, evidenceHash, createdBy, configurationID, recommended sql.NullString
	if err := scanner.Scan(
		&rec.ID, &rec.DomainID, &rec.Path, &rec.Kind, &rec.Body, &rec.TrustTier,
		&sourceCase, &evidenceHash, &createdBy, &rec.CreatedAt, &rec.UpdatedAt,
		&quarantined, &archived, &rec.RecalledCount, &rec.CitedCount, &rec.HelpfulCount,
		&rec.HarmfulCount, &rec.UtilityScore, &configurationID, &policy, &recommended,
	); err != nil {
		return model.MemoryRecord{}, err
	}
	rec.SourceCaseID = sourceCase.String
	rec.EvidenceHash = evidenceHash.String
	rec.CreatedBy = createdBy.String
	rec.ConfigurationID = configurationID.String
	rec.Quarantined = quarantined != 0
	rec.Archived = archived != 0
	rec.PolicyAltering = policy != 0
	if recommended.Valid && recommended.String != "" {
		var value any
		if err := json.Unmarshal([]byte(recommended.String), &value); err == nil {
			rec.RecommendedAnswer = value
		} else {
			rec.RecommendedAnswer = recommended.String
		}
	}
	return rec, nil
}

const memorySelect = `SELECT id, domain_id, path, kind, body, trust_tier, source_case_id, evidence_hash, created_by, created_at, updated_at, quarantined, archived, recalled_count, cited_count, helpful_count, harmful_count, utility_score, configuration_id, policy_altering, recommended_answer FROM memories`

// PutMemory upserts one virtual memory file.
func (s *Store) PutMemory(rec model.MemoryRecord) error {
	recommended := ""
	if rec.RecommendedAnswer != nil {
		raw, err := canonical.JSON(rec.RecommendedAnswer)
		if err != nil {
			return err
		}
		recommended = string(raw)
	}
	_, err := s.db.Exec(s.q(`INSERT INTO memories(
		id, domain_id, path, kind, body, trust_tier, source_case_id, evidence_hash, created_by,
		created_at, updated_at, quarantined, archived, recalled_count, cited_count, helpful_count,
		harmful_count, utility_score, configuration_id, policy_altering, recommended_answer, tenant_id
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(tenant_id, id) DO UPDATE SET
		domain_id = excluded.domain_id, path = excluded.path, kind = excluded.kind, body = excluded.body,
		trust_tier = excluded.trust_tier, source_case_id = excluded.source_case_id, evidence_hash = excluded.evidence_hash,
		created_by = excluded.created_by, updated_at = excluded.updated_at, quarantined = excluded.quarantined,
		archived = excluded.archived, recalled_count = excluded.recalled_count, cited_count = excluded.cited_count,
		helpful_count = excluded.helpful_count, harmful_count = excluded.harmful_count, utility_score = excluded.utility_score,
		configuration_id = excluded.configuration_id, policy_altering = excluded.policy_altering,
		recommended_answer = excluded.recommended_answer`),
		rec.ID, rec.DomainID, rec.Path, rec.Kind, rec.Body, rec.TrustTier, rec.SourceCaseID, rec.EvidenceHash, rec.CreatedBy,
		rec.CreatedAt, rec.UpdatedAt, boolInt(rec.Quarantined), boolInt(rec.Archived), rec.RecalledCount, rec.CitedCount,
		rec.HelpfulCount, rec.HarmfulCount, rec.UtilityScore, rec.ConfigurationID, boolInt(rec.PolicyAltering), recommended, s.currentTenantID(),
	)
	return err
}

// GetMemory loads one memory by id.
func (s *Store) GetMemory(id string) (*model.MemoryRecord, error) {
	row := s.reader().QueryRow(s.q(memorySelect+` WHERE id = ? AND COALESCE(tenant_id, '') = ?`), id, s.currentTenantID())
	rec, err := scanMemory(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetMemoryByPath loads one memory by domain and virtual path.
func (s *Store) GetMemoryByPath(domainID, path string) (*model.MemoryRecord, error) {
	row := s.reader().QueryRow(s.q(memorySelect+` WHERE domain_id = ? AND path = ? AND COALESCE(tenant_id, '') = ?`), domainID, path, s.currentTenantID())
	rec, err := scanMemory(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListMemories returns memories for a domain. Empty kind lists every kind.
func (s *Store) ListMemories(domainID, kind string, includeQuarantined, includeArchived bool) ([]model.MemoryRecord, error) {
	query := memorySelect + ` WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`
	args := []any{domainID, s.currentTenantID()}
	if kind != "" {
		query += ` AND kind = ?`
		args = append(args, kind)
	}
	if !includeQuarantined {
		query += ` AND quarantined = 0`
	}
	if !includeArchived {
		query += ` AND archived = 0`
	}
	query += ` ORDER BY path, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MemoryRecord
	for rows.Next() {
		rec, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteMemory removes one memory row.
func (s *Store) DeleteMemory(id string) error {
	_, err := s.db.Exec(s.q(`DELETE FROM memories WHERE id = ? AND COALESCE(tenant_id, '') = ?`), id, s.currentTenantID())
	return err
}

// PutAntiPrecedent stores a rejected proposed value.
func (s *Store) PutAntiPrecedent(item model.AntiPrecedent) error {
	raw, err := canonical.JSON(item.RejectedValue)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(s.q(`INSERT INTO anti_precedents(id, domain_id, case_id, proposal_id, rejected_value, rationale, actor_id, created_at, evidence_hash, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET rejected_value = excluded.rejected_value, rationale = excluded.rationale, actor_id = excluded.actor_id, evidence_hash = excluded.evidence_hash`),
		item.ID, item.DomainID, item.CaseID, item.ProposalID, string(raw), item.Rationale, item.ActorID, item.CreatedAt, item.EvidenceHash, s.currentTenantID(),
	)
	return err
}

// ListAntiPrecedents returns anti-precedents for a domain.
func (s *Store) ListAntiPrecedents(domainID string) ([]model.AntiPrecedent, error) {
	query, args := s.bindTenant(`SELECT id, domain_id, case_id, proposal_id, rejected_value, rationale, actor_id, created_at, evidence_hash FROM anti_precedents WHERE domain_id = ?`, []any{domainID}, "", true)
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.AntiPrecedent
	for rows.Next() {
		var item model.AntiPrecedent
		var proposalID, actorID, evidenceHash sql.NullString
		var rejected string
		if err := rows.Scan(&item.ID, &item.DomainID, &item.CaseID, &proposalID, &rejected, &item.Rationale, &actorID, &item.CreatedAt, &evidenceHash); err != nil {
			return nil, err
		}
		item.ProposalID = proposalID.String
		item.ActorID = actorID.String
		item.EvidenceHash = evidenceHash.String
		var value any
		if err := json.Unmarshal([]byte(rejected), &value); err == nil {
			item.RejectedValue = value
		} else {
			item.RejectedValue = rejected
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// PutMemoryEmbedding stores a vector for a memory or case.
func (s *Store) PutMemoryEmbedding(item model.MemoryEmbedding) error {
	raw, err := canonical.JSON(item.Vector)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(s.q(`INSERT INTO memory_embeddings(id, domain_id, configuration_id, vector, created_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET domain_id = excluded.domain_id, configuration_id = excluded.configuration_id, vector = excluded.vector, created_at = excluded.created_at`),
		item.ID, item.DomainID, item.ConfigurationID, string(raw), item.CreatedAt, s.currentTenantID(),
	)
	return err
}

// GetMemoryEmbedding loads a stored vector.
func (s *Store) GetMemoryEmbedding(id string) (*model.MemoryEmbedding, error) {
	var item model.MemoryEmbedding
	var configurationID sql.NullString
	var raw string
	query, args := s.bindTenant(`SELECT id, domain_id, configuration_id, vector, created_at FROM memory_embeddings WHERE id = ?`, []any{id}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).
		Scan(&item.ID, &item.DomainID, &configurationID, &raw, &item.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.ConfigurationID = configurationID.String
	if err := json.Unmarshal([]byte(raw), &item.Vector); err != nil {
		return nil, fmt.Errorf("embedding %s: %w", id, err)
	}
	return &item, nil
}

// PutMemoryRecall logs one recall event.
func (s *Store) PutMemoryRecall(item model.MemoryRecall) error {
	_, err := s.db.Exec(s.q(`INSERT INTO memory_recalls(id, domain_id, case_id, memory_id, source, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		item.ID, item.DomainID, item.CaseID, item.MemoryID, item.Source, item.CreatedAt, s.currentTenantID())
	return err
}

// ListMemoryRecalls returns recall events for a case.
func (s *Store) ListMemoryRecalls(caseID string) ([]model.MemoryRecall, error) {
	query, args := s.bindTenant(`SELECT id, domain_id, case_id, memory_id, source, created_at FROM memory_recalls WHERE case_id = ?`, []any{caseID}, "", true)
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MemoryRecall
	for rows.Next() {
		var item model.MemoryRecall
		if err := rows.Scan(&item.ID, &item.DomainID, &item.CaseID, &item.MemoryID, &item.Source, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
