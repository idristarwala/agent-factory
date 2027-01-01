package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

func trustRecordID(domainID, agentID, toolName string) string {
	return domainID + ":" + agentID + ":" + toolName
}

// PutToolTrust stores one tenant-scoped tool track record.
func (s *Store) PutToolTrust(rec model.ToolTrustRecord) error {
	if rec.ID == "" {
		rec.ID = trustRecordID(rec.DomainID, rec.AgentID, rec.ToolName)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO tool_trust_records(id, domain_id, agent_id, tool_name, tier, body, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET tier = excluded.tier, body = excluded.body, updated_at = excluded.updated_at`),
			rec.ID, rec.DomainID, rec.AgentID, rec.ToolName, rec.Tier, string(raw), rec.UpdatedAt, s.tenantKey())
		return err
	})
}

// GetToolTrust loads one tool track record in the current tenant.
func (s *Store) GetToolTrust(domainID, agentID, toolName string) (*model.ToolTrustRecord, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM tool_trust_records WHERE id = ? AND tenant_id = ?`),
		trustRecordID(domainID, agentID, toolName), s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.ToolTrustRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListToolTrust lists tool records for a domain in the current tenant.
func (s *Store) ListToolTrust(domainID string) ([]model.ToolTrustRecord, error) {
	query := `SELECT body FROM tool_trust_records WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY tool_name, agent_id`
	return listJSON[model.ToolTrustRecord](s, query, args...)
}

// PutTierChange appends one recorded tier change.
func (s *Store) PutTierChange(rec model.ToolTierChange) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO tool_tier_changes(id, domain_id, agent_id, tool_name, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)`),
			rec.ID, rec.DomainID, rec.AgentID, rec.ToolName, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// ListTierChanges lists recorded tier changes for a domain.
func (s *Store) ListTierChanges(domainID string) ([]model.ToolTierChange, error) {
	query := `SELECT body FROM tool_tier_changes WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.ToolTierChange](s, query, args...)
}

// PutCriticReview stores one tenant-scoped critic review.
func (s *Store) PutCriticReview(rec model.CriticReview) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO critic_reviews(id, case_id, domain_id, action_id, decision, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET decision = excluded.decision, body = excluded.body`),
			rec.ID, rec.CaseID, rec.DomainID, rec.ActionID, rec.Decision, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetCriticReview loads one critic review in the current tenant.
func (s *Store) GetCriticReview(id string) (*model.CriticReview, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM critic_reviews WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.CriticReview](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListCriticReviews lists critic reviews, optionally filtered by case.
func (s *Store) ListCriticReviews(caseID string) ([]model.CriticReview, error) {
	query := `SELECT body FROM critic_reviews WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if caseID != "" {
		query += ` AND case_id = ?`
		args = append(args, caseID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.CriticReview](s, query, args...)
}
