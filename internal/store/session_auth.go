package store

import (
	"database/sql"
	"encoding/json"
)

// SessionAuth is a stored browser session plus the authority it was minted with.
type SessionAuth struct {
	ID            string
	ActorID       string
	TokenHash     string
	ExpiresAt     string
	CreatedAt     string
	TenantID      string
	TokenID       string
	Scopes        []string
	FullAuthority bool
}

func (s *Store) PutSessionAuth(row SessionAuth) error {
	scopes, err := json.Marshal(row.Scopes)
	if err != nil {
		return err
	}
	if row.Scopes == nil {
		scopes = []byte("[]")
	}
	full := 0
	if row.FullAuthority {
		full = 1
	}
	tenant := row.TenantID
	if tenant == "" {
		tenant = s.currentTenantID()
	}
	_, err = s.db.Exec(s.q(`INSERT INTO sessions(id, actor_id, token_hash, expires_at, created_at, tenant_id, token_id, scopes, full_authority)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET actor_id = excluded.actor_id, token_hash = excluded.token_hash,
		expires_at = excluded.expires_at, token_id = excluded.token_id, scopes = excluded.scopes, full_authority = excluded.full_authority`),
		row.ID, row.ActorID, row.TokenHash, row.ExpiresAt, row.CreatedAt, tenant, row.TokenID, string(scopes), full)
	return err
}

// LookupSession finds a session by id before the request tenant is bound.
// Session ids are unique enough that a cross-tenant collision is refused.
func (s *Store) LookupSession(id string) (*SessionAuth, error) {
	rows, err := s.reader().Query(s.q(`SELECT id, actor_id, token_hash, expires_at, created_at, tenant_id, token_id, scopes, full_authority
		FROM sessions WHERE id = ?`), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found *SessionAuth
	for rows.Next() {
		item, scanErr := scanSessionAuth(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if found != nil {
			return nil, nil
		}
		found = item
	}
	return found, rows.Err()
}

func (s *Store) GetSessionAuth(id string) (*SessionAuth, error) {
	query, args := s.bindTenant(`SELECT id, actor_id, token_hash, expires_at, created_at, tenant_id, token_id, scopes, full_authority
		FROM sessions WHERE id = ?`, []any{id}, "", true)
	row := s.reader().QueryRow(s.q(query), args...)
	item, err := scanSessionAuth(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return item, err
}

// FindTriggerTenant returns the tenant that owns a webhook trigger.
// The lookup is global because webhook requests arrive before a tenant is bound.
// More than one match is treated as unknown.
func (s *Store) FindTriggerTenant(domainID, triggerID string) (string, bool, error) {
	rows, err := s.reader().Query(s.q(`SELECT COALESCE(tenant_id, '') FROM inbound_triggers WHERE id = ? AND domain_id = ?`), triggerID, domainID)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var tenant string
	n := 0
	for rows.Next() {
		if err := rows.Scan(&tenant); err != nil {
			return "", false, err
		}
		n++
		if n > 1 {
			return "", false, nil
		}
	}
	if n == 0 {
		return "", false, rows.Err()
	}
	return tenant, true, rows.Err()
}

func scanSessionAuth(row scanner) (*SessionAuth, error) {
	var item SessionAuth
	var scopes string
	var tenant, tokenID sql.NullString
	var full int
	err := row.Scan(&item.ID, &item.ActorID, &item.TokenHash, &item.ExpiresAt, &item.CreatedAt, &tenant, &tokenID, &scopes, &full)
	if err != nil {
		return nil, err
	}
	item.TenantID = tenant.String
	item.TokenID = tokenID.String
	item.FullAuthority = full == 1
	if scopes != "" {
		_ = json.Unmarshal([]byte(scopes), &item.Scopes)
	}
	return &item, nil
}
