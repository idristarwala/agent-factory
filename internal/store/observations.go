package store

import (
	"database/sql"
	"encoding/json"
)

// ObservationRecord is one content-addressed raw tool observation.
type ObservationRecord struct {
	ID        string `json:"id"`
	CaseID    string `json:"case_id"`
	DomainID  string `json:"domain_id"`
	ToolName  string `json:"tool_name"`
	SHA256    string `json:"sha256"`
	Bytes     int    `json:"bytes"`
	Runes     int    `json:"runes"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

// PutObservation stores a content-addressed observation. Duplicate hashes in the same case are ignored.
func (s *Store) PutObservation(rec ObservationRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO observation_archive(id, case_id, domain_id, content_hash, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, case_id, content_hash) DO NOTHING`),
			rec.ID, rec.CaseID, rec.DomainID, rec.SHA256, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetObservation loads one observation owned by a case in the current tenant.
func (s *Store) GetObservation(caseID, hash string) (*ObservationRecord, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM observation_archive WHERE tenant_id = ? AND case_id = ? AND content_hash = ?`),
		s.tenantKey(), caseID, hash).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[ObservationRecord](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// PutModelFact upserts one learned capability fact.
func (s *Store) PutModelFact(provider, model, capability, body, createdAt string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO model_facts(provider, model, capability, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, provider, model, capability) DO UPDATE SET body = excluded.body`),
			provider, model, capability, body, createdAt, s.tenantKey())
		return err
	})
}
